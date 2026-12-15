// edicto watches the BOE's Tablón Edictal Único for traffic notices that name the owner's plates,
// and answers the edicto_ commands that switchboard forwards from the services bot.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/PlatanosVerdes/edicto/internal/plate"
	"github.com/PlatanosVerdes/edicto/internal/store"
	"github.com/PlatanosVerdes/edicto/internal/teu"
)

var buildVersion = "local"

const (
	apiURL = "https://api.telegram.org/bot"
	// Pause between TEU queries, to stay a polite client.
	queryPause  = time.Second
	retryAfter  = time.Hour
	retriesLeft = 3
)

type config struct {
	token   string
	chat    int64
	dataDir string
	checkAt time.Duration // offset from local midnight
	port    string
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
	st, err := store.Open(filepath.Join(cfg.dataDir, "state.json"))
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := &http.Client{Timeout: 30 * time.Second}
	a := &app{cfg: cfg, st: st, log: log, client: client, teu: &teu.Client{HTTP: client}}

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

	log.Info("listening", "addr", srv.Addr, "vehicles", len(st.Snapshot().Vehicles), "version", buildVersion)
	a.daily(ctx)

	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

type app struct {
	cfg    config
	st     *store.Store
	log    *slog.Logger
	client *http.Client
	teu    *teu.Client
	// One check at a time: the daily one and a /edicto_buscar must not interleave.
	checking sync.Mutex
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
		_, err := a.check(ctx, a.st.Snapshot().Vehicles, true)
		if err == nil || ctx.Err() != nil {
			return
		}
		a.log.Error("check failed", "attempt", attempt, "err", err)
		if attempt == retriesLeft {
			a.send(ctx, "No he podido consultar el Tablón Edictal hoy: "+err.Error()+
				"\nMañana lo vuelvo a intentar; /edicto_buscar para probar ahora.")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retryAfter):
		}
	}
}

// check searches every plate's variants and sends one message per plate with notices not sent
// before. It returns how many new notices it sent.
// Only a full check counts as the day's: a single new plate's must not skip the others.
func (a *app) check(ctx context.Context, vehicles []store.Vehicle, full bool) (int, error) {
	a.checking.Lock()
	defer a.checking.Unlock()

	sent := 0
	var errs []error
	for _, v := range vehicles {
		notices, err := a.search(ctx, v.Plate)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", v.Plate, err))
			continue
		}
		ids := make([]string, len(notices))
		for i, n := range notices {
			ids[i] = n.ID
		}
		fresh, err := a.st.MarkSeen(v.Plate, ids)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if len(fresh) == 0 {
			continue
		}
		var lines []string
		for _, n := range notices {
			if slices.Contains(fresh, n.ID) {
				lines = append(lines, describe(n))
			}
		}
		a.send(ctx, fmt.Sprintf("%s aparece en %d anuncio(s) nuevo(s) del Tablón Edictal:\n\n%s\n\n"+
			"Abre el PDF y busca la matrícula: ahí están el expediente, el órgano y el plazo.",
			label(v), len(fresh), strings.Join(lines, "\n\n")))
		sent += len(fresh)
	}
	err := errors.Join(errs...)
	if full {
		if serr := a.st.Checked(time.Now(), err); serr != nil {
			a.log.Error("could not save the state", "err", serr)
		}
	}
	a.log.Info("check done", "vehicles", len(vehicles), "new", sent, "err", err)
	return sent, err
}

func (a *app) search(ctx context.Context, p string) ([]teu.Notice, error) {
	var all []teu.Notice
	for i, q := range plate.Queries(p) {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(queryPause):
			}
		}
		notices, err := a.teu.Search(ctx, q)
		if err != nil {
			return nil, err
		}
		for _, n := range notices {
			if !slices.ContainsFunc(all, func(x teu.Notice) bool { return x.ID == n.ID }) {
				all = append(all, n)
			}
		}
	}
	return all, nil
}

func describe(n teu.Notice) string {
	parts := []string{n.Publisher, n.Title, n.Bulletin, n.URL}
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n")
}

func label(v store.Vehicle) string {
	if v.Name == "" {
		return v.Plate
	}
	return v.Plate + " (" + v.Name + ")"
}

type command struct {
	Name        string `json:"command"`
	Description string `json:"description"`
}

var commands = []command{
	{"edicto_alta", "Vigilar una matrícula: /edicto_alta 1234ABC moto"},
	{"edicto_baja", "Dejar de vigilar una matrícula"},
	{"edicto_lista", "Matrículas vigiladas y última consulta"},
	{"edicto_buscar", "Consultar el Tablón Edictal ahora"},
}

func (a *app) serveCommands(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(commands)
}

type update struct {
	Message *struct {
		Chat struct {
			ID int64 `json:"id"`
		} `json:"chat"`
		Text string `json:"text"`
	} `json:"message"`
}

func (a *app) serveUpdate(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var u update
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&u); err != nil {
		http.Error(w, "bad update", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
	if u.Message == nil || u.Message.Chat.ID != a.cfg.chat {
		return
	}
	// switchboard waits 15 s at most; searches take longer.
	go a.handle(ctx, u.Message.Text)
}

func (a *app) handle(ctx context.Context, text string) {
	name, args := parseCommand(text)
	switch name {
	case "edicto_alta":
		a.add(ctx, args)
	case "edicto_baja":
		a.remove(ctx, args)
	case "edicto_lista":
		a.send(ctx, a.listing())
	case "edicto_buscar":
		vehicles := a.st.Snapshot().Vehicles
		if len(vehicles) == 0 {
			a.send(ctx, "No vigilo ninguna matrícula. Añade una con /edicto_alta 1234ABC")
			return
		}
		a.send(ctx, "Consultando el Tablón Edictal...")
		sent, err := a.check(ctx, vehicles, true)
		switch {
		case err != nil:
			a.send(ctx, "La consulta falló: "+err.Error())
		case sent == 0:
			a.send(ctx, fmt.Sprintf("Nada nuevo para %d matrícula(s).", len(vehicles)))
		}
	}
}

// parseCommand splits "/edicto_alta@Bot 1234 ABC moto" into its name and arguments.
func parseCommand(text string) (string, []string) {
	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return "", nil
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(fields[0], "/"), "@")
	return strings.ToLower(name), fields[1:]
}

// splitPlate takes the plate from the front of the arguments, written joined or in pieces
// ("1234 ABC", "B 1234 XY"), and leaves the rest as the vehicle's name.
func splitPlate(args []string) (string, string, error) {
	for n := min(len(args), 3); n >= 1; n-- {
		if p, err := plate.Normalize(strings.Join(args[:n], "")); err == nil {
			return p, strings.Join(args[n:], " "), nil
		}
	}
	if len(args) == 0 {
		return "", "", errors.New("falta la matrícula")
	}
	_, err := plate.Normalize(args[0])
	return "", "", err
}

func (a *app) add(ctx context.Context, args []string) {
	p, name, err := splitPlate(args)
	if err != nil {
		a.send(ctx, "No la añado: "+err.Error()+"\nEjemplo: /edicto_alta 1234ABC moto")
		return
	}
	v := store.Vehicle{Plate: p, Name: name}
	isNew, err := a.st.Add(v)
	if err != nil {
		a.send(ctx, "No pude guardarla: "+err.Error())
		return
	}
	if !isNew {
		a.send(ctx, "Ya la vigilaba; nombre actualizado: "+label(v))
		return
	}
	a.send(ctx, fmt.Sprintf("Vigilando %s. La busco ahora como %s y cada día a las %s.",
		label(v), strings.Join(plate.Queries(p), ", "), clock(a.cfg.checkAt)))
	sent, err := a.check(ctx, []store.Vehicle{v}, false)
	switch {
	case err != nil:
		a.send(ctx, "La primera búsqueda falló: "+err.Error()+"\nLo reintento en la consulta diaria.")
	case sent == 0:
		a.send(ctx, "Ahora mismo no aparece en ningún anuncio.")
	}
}

func (a *app) remove(ctx context.Context, args []string) {
	p, _, err := splitPlate(args)
	if err != nil {
		a.send(ctx, "Dime cuál: /edicto_baja 1234ABC")
		return
	}
	removed, err := a.st.Remove(p)
	switch {
	case err != nil:
		a.send(ctx, "No pude quitarla: "+err.Error())
	case !removed:
		a.send(ctx, p+" no estaba en la lista.")
	default:
		a.send(ctx, "Ya no vigilo "+p+".")
	}
}

func (a *app) listing() string {
	st := a.st.Snapshot()
	if len(st.Vehicles) == 0 {
		return "No vigilo ninguna matrícula. Añade una con /edicto_alta 1234ABC moto"
	}
	var b strings.Builder
	b.WriteString("Matrículas vigiladas:\n")
	for _, v := range st.Vehicles {
		fmt.Fprintf(&b, "\n%s, %d anuncio(s) encontrados", label(v), len(st.Seen[v.Plate]))
	}
	if st.LastCheck.IsZero() {
		b.WriteString("\n\nAún no he hecho la consulta diaria.")
	} else {
		fmt.Fprintf(&b, "\n\nÚltima consulta: %s", st.LastCheck.Local().Format("02/01 15:04"))
	}
	if st.LastError != "" {
		b.WriteString("\nFalló: " + st.LastError)
	}
	fmt.Fprintf(&b, "\nConsulto cada día a las %s.", clock(a.cfg.checkAt))
	return b.String()
}

func clock(d time.Duration) string {
	return fmt.Sprintf("%02d:%02d", int(d.Hours()), int(d.Minutes())%60)
}

func (a *app) send(ctx context.Context, text string) {
	form := url.Values{
		"chat_id":                  {strconv.FormatInt(a.cfg.chat, 10)},
		"text":                     {text},
		"disable_web_page_preview": {"true"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+a.cfg.token+"/sendMessage",
		bytes.NewBufferString(form.Encode()))
	if err != nil {
		a.log.Error("could not build the message", "err", err)
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.client.Do(req)
	if err != nil {
		// The URL holds the token; keep it out of the logs.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		a.log.Error("could not send the message", "err", err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		a.log.Error("Telegram refused the message", "status", resp.StatusCode)
	}
}
