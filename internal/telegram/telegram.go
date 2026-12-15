// Package telegram is the small part of the Bot API edicto needs: messages with inline buttons,
// edited in place.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const apiURL = "https://api.telegram.org/bot"

type Button struct {
	Text string `json:"text"`
	Data string `json:"callback_data,omitempty"`
	URL  string `json:"url,omitempty"`
}

// Keyboard is rows of inline buttons.
type Keyboard [][]Button

type Bot struct {
	Token  string
	Chat   int64
	HTTP   *http.Client
	APIURL string // tests only
}

// Send posts an HTML message and returns its id.
func (b *Bot) Send(ctx context.Context, html string, kb Keyboard) (int64, error) {
	params := map[string]any{"chat_id": b.Chat, "text": html}
	var sent struct {
		MessageID int64 `json:"message_id"`
	}
	err := b.call(ctx, "sendMessage", withText(params, kb), &sent)
	return sent.MessageID, err
}

// Edit replaces a message's text and buttons. An unchanged message is not an error.
func (b *Bot) Edit(ctx context.Context, id int64, html string, kb Keyboard) error {
	params := map[string]any{"chat_id": b.Chat, "message_id": id, "text": html}
	err := b.call(ctx, "editMessageText", withText(params, kb), nil)
	if err != nil && strings.Contains(err.Error(), "message is not modified") {
		return nil
	}
	return err
}

// Delete removes a message, the owner's own too: a bot may delete incoming messages in a private
// chat.
func (b *Bot) Delete(ctx context.Context, id int64) error {
	return b.call(ctx, "deleteMessage", map[string]any{"chat_id": b.Chat, "message_id": id}, nil)
}

// Answer stops a pressed button's spinner, with an optional toast.
func (b *Bot) Answer(ctx context.Context, callbackID, toast string) error {
	return b.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": callbackID, "text": toast}, nil)
}

func withText(params map[string]any, kb Keyboard) map[string]any {
	params["parse_mode"] = "HTML"
	params["link_preview_options"] = map[string]bool{"is_disabled": true}
	if kb == nil {
		kb = Keyboard{}
	}
	params["reply_markup"] = map[string]any{"inline_keyboard": kb}
	return params
}

func (b *Bot) call(ctx context.Context, method string, params map[string]any, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	base := b.APIURL
	if base == "" {
		base = apiURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+b.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.HTTP.Do(req)
	if err != nil {
		// The URL holds the token; keep it out of the logs.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			return uerr.Err
		}
		return err
	}
	defer resp.Body.Close()
	var answer struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if !answer.OK {
		return fmt.Errorf("%s: %s", method, answer.Description)
	}
	if out != nil {
		return json.Unmarshal(answer.Result, out)
	}
	return nil
}

// Update is the part of a Telegram update edicto reads.
type Update struct {
	Message *struct {
		MessageID int64 `json:"message_id"`
		Chat      struct {
			ID int64 `json:"id"`
		} `json:"chat"`
		Text string `json:"text"`
	} `json:"message"`
	Callback *struct {
		ID      string `json:"id"`
		Data    string `json:"data"`
		Message *struct {
			MessageID int64 `json:"message_id"`
			Chat      struct {
				ID int64 `json:"id"`
			} `json:"chat"`
		} `json:"message"`
	} `json:"callback_query"`
}
