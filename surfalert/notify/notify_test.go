package notify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"swellwatch/shared"
)

// fakeSender records what it sent and fails while failures > 0.
type fakeSender struct {
	channel  string
	err      error
	failures int
	sent     []string
}

func (f *fakeSender) Channel() string { return f.channel }

func (f *fakeSender) Send(_ context.Context, to, text string) error {
	if f.failures > 0 {
		f.failures--
		return f.err
	}
	f.sent = append(f.sent, to+": "+text)
	return nil
}

type memLedger map[string]bool

func (m memLedger) Delivered(_ context.Context, id, ch string) (bool, error) {
	return m[id+"/"+ch], nil
}

func (m memLedger) Record(_ context.Context, id, ch string) error {
	m[id+"/"+ch] = true
	return nil
}

var user = shared.UserPreferences{
	UserID:   "u1",
	Contacts: map[string]string{"telegram": "42", "email": "u1@example.com"},
}

func TestRetrySkipsChannelsAlreadyDelivered(t *testing.T) {
	tg := &fakeSender{channel: "telegram"}
	email := &fakeSender{channel: "email", err: errors.New("smtp timeout"), failures: 1}
	d := NewDispatcher(memLedger{}, tg, email)

	if err := d.Send(context.Background(), "r1", user, "hi"); err == nil {
		t.Fatal("first attempt should report the email failure")
	}
	if err := d.Send(context.Background(), "r1", user, "hi"); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(tg.sent) != 1 {
		t.Errorf("telegram sent %d times, want 1", len(tg.sent))
	}
	if len(email.sent) != 1 {
		t.Errorf("email sent %d times, want 1", len(email.sent))
	}
}

func TestPermanentFailureIsNotRetried(t *testing.T) {
	tg := &fakeSender{channel: "telegram", err: Permanent(errors.New("bot was blocked")), failures: 1}
	d := NewDispatcher(memLedger{}, tg)

	err := d.Send(context.Background(), "r1", shared.UserPreferences{UserID: "u1", Contacts: map[string]string{"telegram": "42"}}, "hi")
	if err != nil {
		t.Fatalf("permanent failure should not ask for a retry, got %v", err)
	}
}

func TestChannelsWithoutSenderAreSkipped(t *testing.T) {
	tg := &fakeSender{channel: "telegram"}
	d := NewDispatcher(memLedger{}, tg) // no email sender

	if err := d.Send(context.Background(), "r1", user, "hi"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(tg.sent) != 1 || tg.sent[0] != "42: hi" {
		t.Errorf("telegram sent %v, want one message to 42", tg.sent)
	}
	if d.Enabled("email") || !d.Enabled("telegram") {
		t.Errorf("enabled channels = %v, want [telegram]", d.Channels())
	}
}

func TestTelegramClassifiesErrors(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/botTOKEN/sendMessage") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if err := r.ParseForm(); err != nil || r.Form.Get("chat_id") != "42" || r.Form.Get("text") != "hi" {
			t.Errorf("unexpected form %v", r.Form)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"ok":false,"description":"test"}`))
	}))
	defer srv.Close()

	tg := NewTelegram("TOKEN")
	tg.baseURL = srv.URL

	cases := []struct {
		status          int
		wantErr, wantPm bool
	}{
		{http.StatusOK, false, false},
		{http.StatusForbidden, true, true},        // user blocked the bot
		{http.StatusBadRequest, true, true},       // chat not found
		{http.StatusTooManyRequests, true, false}, // rate limited: retry
		{http.StatusBadGateway, true, false},
	}
	for _, c := range cases {
		status = c.status
		err := tg.Send(context.Background(), "42", "hi")
		if (err != nil) != c.wantErr || IsPermanent(err) != c.wantPm {
			t.Errorf("status %d: err=%v permanent=%v, want err=%v permanent=%v",
				c.status, err, IsPermanent(err), c.wantErr, c.wantPm)
		}
	}
}

func TestTwilioClassifiesErrors(t *testing.T) {
	status := http.StatusCreated
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2010-04-01/Accounts/ACtest/Messages.json" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if u, p, ok := r.BasicAuth(); !ok || u != "ACtest" || p != "SECRET" {
			t.Errorf("unexpected basic auth %q %q %v", u, p, ok)
		}
		if err := r.ParseForm(); err != nil || r.Form.Get("To") != "+15551234567" ||
			r.Form.Get("From") != "+15557654321" || r.Form.Get("Body") != "Sat - good\n- 7-9 AM" {
			t.Errorf("unexpected form %v", r.Form)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"code":21211,"message":"test"}`))
	}))
	defer srv.Close()

	tw := NewTwilio("ACtest", "SECRET", "+15557654321")
	tw.baseURL = srv.URL

	cases := []struct {
		status          int
		wantErr, wantPm bool
	}{
		{http.StatusCreated, false, false},
		{http.StatusBadRequest, true, true},       // invalid number, or the user replied STOP
		{http.StatusUnauthorized, true, true},     // bad credentials
		{http.StatusTooManyRequests, true, false}, // rate limited: retry
		{http.StatusServiceUnavailable, true, false},
	}
	for _, c := range cases {
		status = c.status
		err := tw.Send(context.Background(), "+15551234567", "Sat — good\n• 7–9 AM")
		if (err != nil) != c.wantErr || IsPermanent(err) != c.wantPm {
			t.Errorf("status %d: err=%v permanent=%v, want err=%v permanent=%v",
				c.status, err, IsPermanent(err), c.wantErr, c.wantPm)
		}
	}
}

func TestTwilioUsesMessagingService(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("MessagingServiceSid") != "MGabc" || r.Form.Has("From") {
			t.Errorf("unexpected form %v", r.Form)
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	tw := NewTwilio("ACtest", "SECRET", "MGabc")
	tw.baseURL = srv.URL
	if err := tw.Send(context.Background(), "+15551234567", "hi"); err != nil {
		t.Fatal(err)
	}
}
