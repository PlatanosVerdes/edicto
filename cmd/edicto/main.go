// edicto watches the BOE's Tablón Edictal Único for traffic notices that name the owner's plates,
// and answers the edicto_ commands that switchboard forwards from the services bot.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/PlatanosVerdes/edicto/internal/ident"
	"github.com/PlatanosVerdes/edicto/internal/store"
	"github.com/PlatanosVerdes/edicto/internal/telegram"
	"github.com/PlatanosVerdes/edicto/internal/teu"
)

var buildVersion = "local"

const (
	// Pause between TEU queries, to stay a polite client.
	queryPause  = time.Second
	retryAfter  = time.Hour
	retriesLeft = 3
)

type config struct {
	token    string
	stateKey string
	chat     int64
	dataDir  string
	checkAt  time.Duration // offset from local midnight
	port     string
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if os.Getenv("EDICTO_LOG_JSON") == "1" {
		log = slog.New(slog.NewJSONHandler(os.Stderr, nil))
	}
	if err := run(log); err != nil {
		log.Error("edicto stopped", "err", err)
		os.Exit(1)
	}
}

func loadConfig() (config, error) {
	c := config{
		token:   os.Getenv("EDICTO_TELEGRAM_TOKEN"),
		dataDir: envOr("EDICTO_DATA", "/data"),
		port:    envOr("EDICTO_PORT", "8000"),
	}
	if c.token == "" {
		return c, errors.New("EDICTO_TELEGRAM_TOKEN is not set")
	}
	c.stateKey = os.Getenv("EDICTO_STATE_KEY")
	if c.stateKey == "" {
		return c, errors.New("EDICTO_STATE_KEY is not set (openssl rand -base64 32)")
	}
	chat, err := strconv.ParseInt(os.Getenv("EDICTO_TELEGRAM_CHAT"), 10, 64)
	if err != nil {
		return c, errors.New("EDICTO_TELEGRAM_CHAT is not a chat id")
	}
	c.chat = chat
	at, err := time.Parse("15:04", envOr("EDICTO_CHECK_AT", "09:00"))
	if err != nil {
		return c, fmt.Errorf("EDICTO_CHECK_AT: %w", err)
	}
	c.checkAt = time.Duration(at.Hour())*time.Hour + time.Duration(at.Minute())*time.Minute
	return c, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run(log *slog.Logger) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.dataDir, "state.json"), cfg.stateKey)
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := &http.Client{Timeout: 30 * time.Second}
	a := &app{cfg: cfg, st: st, log: log, teu: &teu.Client{HTTP: client},
		bot: &telegram.Bot{Token: cfg.token, Chat: cfg.chat, HTTP: client}}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"status":"ok","version":%q}`, buildVersion)
	})
	mux.HandleFunc("GET /telegram/commands", a.serveCommands)
	mux.HandleFunc("POST /telegram/update", func(w http.ResponseWriter, r *http.Request) {
		a.serveUpdate(ctx, w, r)
	})
	srv := &http.Server{Addr: ":" + cfg.port, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server stopped", "err", err)
			stop()
		}
	}()

	log.Info("listening", "addr", srv.Addr, "watches", len(st.Snapshot().Watches), "version", buildVersion)
	a.daily(ctx)

	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

type app struct {
	cfg config
	st  *store.Store
	log *slog.Logger
	teu *teu.Client
	bot *telegram.Bot
	// One check at a time: the daily one and a /edicto_buscar must not interleave.
	checking sync.Mutex

	mu      sync.Mutex
	waiting *prompt
}

// daily runs the check at cfg.checkAt every day, and at start when today's was missed.
func (a *app) daily(ctx context.Context) {
	for {
		now := time.Now()
		next := nextRun(now, a.st.Snapshot().LastCheck, a.cfg.checkAt)
		a.log.Info("next check", "at", next.Format(time.DateTime))
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
		a.checkWithRetries(ctx)
	}
}

// nextRun is today's slot if it passed without a check, else the next slot to come.
func nextRun(now, lastCheck time.Time, at time.Duration) time.Time {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location()).Add(at)
	if !now.Before(today) && lastCheck.Before(today) {
		return now
	}
	if now.Before(today) {
		return today
	}
	return time.Date(y, m, d+1, 0, 0, 0, 0, now.Location()).Add(at)
}

func (a *app) checkWithRetries(ctx context.Context) {
	for attempt := 1; ; attempt++ {
		_, err := a.check(ctx, a.st.Snapshot().Watches, true)
		if err == nil || ctx.Err() != nil {
			return
		}
		a.log.Error("check failed", "attempt", attempt, "err", err)
		if attempt == retriesLeft {
			a.send(ctx, "No he podido consultar el Tablón Edictal hoy.\n<i>"+esc(err.Error())+
				"</i>\n\nMañana lo vuelvo a intentar.", telegram.Keyboard{{{Text: "Buscar ahora", Data: cbCheck}}})
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retryAfter):
		}
	}
}

// check searches every plate's variants and sends each notice not sent before as a message of its
// own. It returns how many it sent.
// Only a full check counts as the day's: a single new plate's must not skip the others.
func (a *app) check(ctx context.Context, watches []store.Watch, full bool) (int, error) {
	a.checking.Lock()
	defer a.checking.Unlock()

	sent := 0
	var errs []error
	for i, w := range watches {
		hits, err := a.search(ctx, w)
		if err != nil {
			// The error reaches logs and the panel, so it names the watch by position, not by id.
			errs = append(errs, fmt.Errorf("búsqueda %d: %w", i+1, err))
			continue
		}
		ids := make([]string, len(hits))
		for j, h := range hits {
			ids[j] = h.ID
		}
		fresh, err := a.st.MarkSeen(w.ID, ids)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, h := range hits {
			if slices.Contains(fresh, h.ID) {
				a.send(ctx, noticeMessage(w, h.Notice, h.byName), telegram.Keyboard{{{Text: "Abrir el PDF", URL: h.URL}}})
				sent++
			}
		}
	}
	err := errors.Join(errs...)
	if full {
		if serr := a.st.Checked(time.Now(), err); serr != nil {
			a.log.Error("could not save the state", "err", serr)
		}
	}
	a.log.Info("check done", "watches", len(watches), "new", sent, "err", err)
	return sent, err
}

type query struct {
	text   string
	byName bool
}

// queries are a watch's search terms. A person is also searched by name, for the notices that
// hide the DNI; those hits are only possible matches.
func queries(w store.Watch) []query {
	var qs []query
	if w.Kind == ident.Case {
		return []query{{text: w.ID}}
	}
	for _, q := range ident.Queries(w.ID) {
		qs = append(qs, query{text: q})
	}
	if w.Kind == ident.Person {
		if n, err := ident.ParseName(w.Name); err == nil {
			for _, q := range ident.NameQueries(n) {
				qs = append(qs, query{text: q, byName: true})
			}
		}
	}
	return qs
}

type hit struct {
	teu.Notice
	byName bool
}

func (a *app) search(ctx context.Context, w store.Watch) ([]hit, error) {
	var all []hit
	for i, q := range queries(w) {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(queryPause):
			}
		}
		notices, err := a.teu.Search(ctx, q.text)
		if err != nil {
			return nil, err
		}
		for _, n := range notices {
			j := slices.IndexFunc(all, func(h hit) bool { return h.ID == n.ID })
			switch {
			case j < 0:
				all = append(all, hit{Notice: n, byName: q.byName})
			case !q.byName:
				all[j].byName = false
			}
		}
	}
	return all, nil
}
