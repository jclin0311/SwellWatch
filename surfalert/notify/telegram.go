package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"swellwatch/shared"
)

const telegramAPI = "https://api.telegram.org"

// Telegram sends messages through a Telegram bot.
type Telegram struct {
	token   string
	baseURL string // overridable in tests
	http    *http.Client
}

func NewTelegram(token string) *Telegram {
	return &Telegram{token: token, baseURL: telegramAPI, http: &http.Client{Timeout: 10 * time.Second}}
}

func (t *Telegram) Channel() string { return shared.ChannelTelegram }

// Send posts to sendMessage. 400 and 403 (bad chat id, bot blocked or never
// started) are permanent; 429, 5xx and network errors are worth a retry.
func (t *Telegram) Send(ctx context.Context, chatID, text string) error {
	form := url.Values{}
	form.Set("chat_id", chatID)
	form.Set("text", text)
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", t.baseURL, t.token)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.http.Do(req)
	if err != nil {
		// Strip the URL from the error so the bot token never reaches the logs.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("telegram request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}

	var body struct {
		Description string `json:"description"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body)
	err = fmt.Errorf("telegram status %d: %s", resp.StatusCode, body.Description)
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusForbidden {
		return Permanent(err)
	}
	return err
}
