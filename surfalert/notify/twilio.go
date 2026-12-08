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

const twilioAPI = "https://api.twilio.com"

// Twilio sends SMS through the Twilio Messages API.
type Twilio struct {
	sid     string // Account SID (AC...)
	token   string // Auth Token
	from    string // sending number (+1555...) or Messaging Service SID (MG...)
	baseURL string // overridable in tests
	http    *http.Client
}

func NewTwilio(sid, token, from string) *Twilio {
	return &Twilio{sid: sid, token: token, from: from, baseURL: twilioAPI, http: &http.Client{Timeout: 10 * time.Second}}
}

func (t *Twilio) Channel() string { return shared.ChannelSMS }

// Send posts to the Messages resource. 400 (invalid or unsubscribed number,
// body too long), 401/403 (bad credentials) and 404 (unknown account) are
// permanent; 429, 5xx and network errors are worth a retry.
func (t *Twilio) Send(ctx context.Context, to, text string) error {
	form := url.Values{}
	form.Set("To", to)
	if strings.HasPrefix(t.from, "MG") {
		form.Set("MessagingServiceSid", t.from)
	} else {
		form.Set("From", t.from)
	}
	form.Set("Body", smsText(text))
	endpoint := fmt.Sprintf("%s/2010-04-01/Accounts/%s/Messages.json", t.baseURL, url.PathEscape(t.sid))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.SetBasicAuth(t.sid, t.token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.http.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("twilio request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 { // Twilio answers 201 Created
		return nil
	}

	var body struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body)
	err = fmt.Errorf("twilio status %d (code %d): %s", resp.StatusCode, body.Code, body.Message)
	switch resp.StatusCode {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return Permanent(err)
	}
	return err
}

// gsmReplacer maps the report's typographic characters to ASCII. One character
// outside the GSM-7 alphabet makes the whole SMS UCS-2, which fits 70 characters
// per segment instead of 160 and so roughly doubles the cost.
var gsmReplacer = strings.NewReplacer(
	"—", "-", // em dash
	"–", "-", // en dash
	"•", "-", // bullet
	"’", "'",
	"‘", "'",
	"“", `"`,
	"”", `"`,
	"…", "...",
)

func smsText(s string) string { return gsmReplacer.Replace(s) }
