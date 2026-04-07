package telegram

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

const apiBase = "https://api.telegram.org/bot"

// Bot sends Telegram messages
type Bot struct {
	token  string
	chatID string
	http   *http.Client
	noop   bool // true when no credentials configured
}

type sendMessageReq struct {
	ChatID    string `json:"chat_id"`
	Text      string `json:"text"`
	ParseMode string `json:"parse_mode"`
}

type telegramResp struct {
	OK          bool   `json:"ok"`
	Description string `json:"description"`
}

// New creates a Telegram bot. If token or chatID are empty, messages are only logged.
func New(token, chatID string) *Bot {
	noop := token == "" || chatID == ""
	if noop {
		log.Println("[telegram] no credentials configured — alerts will be logged only")
	}
	return &Bot{
		token:  token,
		chatID: chatID,
		http:   &http.Client{Timeout: 10 * time.Second},
		noop:   noop,
	}
}

// Send posts a message. Falls back to local log if credentials are absent.
func (b *Bot) Send(text string) error {
	log.Printf("[telegram] %s", text)
	if b.noop {
		return nil
	}

	payload, err := json.Marshal(sendMessageReq{
		ChatID:    b.chatID,
		Text:      text,
		ParseMode: "HTML",
	})
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}

	url := apiBase + b.token + "/sendMessage"
	resp, err := b.http.Post(url, "application/json", bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("post: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	var tr telegramResp
	if err := json.Unmarshal(body, &tr); err != nil {
		return fmt.Errorf("unmarshal response: %w", err)
	}
	if !tr.OK {
		return fmt.Errorf("telegram API error: %s", tr.Description)
	}
	return nil
}

// Sendf is a convenience formatting wrapper
func (b *Bot) Sendf(format string, args ...any) error {
	return b.Send(fmt.Sprintf(format, args...))
}
