// Package notify delivers messages to users over any number of channels.
//
// Each channel (Telegram and SMS via Twilio today; email later) implements Sender. The
// Dispatcher sends one message on every channel a user has a contact for, and
// records each successful delivery in a Ledger so that a retried message skips
// the channels that already got it.
package notify

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"

	"swellwatch/shared"
)

// Sender delivers text to one address on one channel.
// To add a channel, implement Sender and register it in surfalert's main.
type Sender interface {
	Channel() string // one of the shared.Channel* constants
	Send(ctx context.Context, to, text string) error
}

// PermanentError marks a failure that retrying cannot fix, such as a blocked
// bot or an invalid address. Senders wrap such failures with Permanent.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent wraps err so the Dispatcher does not retry it.
func Permanent(err error) error { return &PermanentError{Err: err} }

// IsPermanent reports whether err, or anything it wraps, is a PermanentError.
func IsPermanent(err error) bool {
	var p *PermanentError
	return errors.As(err, &p)
}

// Ledger remembers which (message, channel) pairs were delivered.
type Ledger interface {
	Delivered(ctx context.Context, messageID, channel string) (bool, error)
	Record(ctx context.Context, messageID, channel string) error
}

// Dispatcher fans a message out to all of a user's channels.
type Dispatcher struct {
	senders map[string]Sender
	ledger  Ledger
}

func NewDispatcher(ledger Ledger, senders ...Sender) *Dispatcher {
	d := &Dispatcher{senders: map[string]Sender{}, ledger: ledger}
	for _, s := range senders {
		d.senders[s.Channel()] = s
	}
	return d
}

// Enabled reports whether this server has a sender for channel.
func (d *Dispatcher) Enabled(channel string) bool {
	_, ok := d.senders[channel]
	return ok
}

// Channels lists the enabled channels, sorted.
func (d *Dispatcher) Channels() []string {
	out := make([]string, 0, len(d.senders))
	for c := range d.senders {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// Send delivers text for messageID on every channel the user has a contact for.
//
// Channels already recorded for messageID are skipped. Permanent failures are
// logged and dropped. Temporary failures are returned together, so the caller
// can retry the whole message: the retry only reaches the channels that failed.
// When no channel can deliver, the message is logged, so the app also runs
// without any third-party account.
func (d *Dispatcher) Send(ctx context.Context, messageID string, prefs shared.UserPreferences, text string) error {
	channels := make([]string, 0, len(prefs.Contacts))
	for c := range prefs.Contacts {
		channels = append(channels, c)
	}
	sort.Strings(channels) // deterministic order for logs and tests

	var temporary []error
	attempted := 0
	for _, channel := range channels {
		sender, ok := d.senders[channel]
		if !ok {
			log.Printf("notify %s: channel %s is not enabled on this server, skipping", prefs.UserID, channel)
			continue
		}
		attempted++

		done, err := d.ledger.Delivered(ctx, messageID, channel)
		if err != nil {
			temporary = append(temporary, fmt.Errorf("%s: check ledger: %w", channel, err))
			continue
		}
		if done {
			log.Printf("notify %s: %s already delivered for %s, skipping", prefs.UserID, channel, messageID)
			continue
		}

		if err := sender.Send(ctx, prefs.Contacts[channel], text); err != nil {
			if IsPermanent(err) {
				log.Printf("notify %s: %s failed permanently, not retrying: %v", prefs.UserID, channel, err)
				continue
			}
			temporary = append(temporary, fmt.Errorf("%s: %w", channel, err))
			continue
		}
		// If recording fails after a successful send, a retry may send this
		// channel again: the at-least-once trade-off, in a very small window.
		if err := d.ledger.Record(ctx, messageID, channel); err != nil {
			log.Printf("notify %s: %s sent but not recorded: %v", prefs.UserID, channel, err)
		}
		log.Printf("notify %s: sent via %s", prefs.UserID, channel)
	}

	if attempted == 0 {
		log.Printf("[notify -> %s, no enabled channel]\n%s", prefs.UserID, indent(text))
	}
	return errors.Join(temporary...)
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}
