package shared

import (
	"fmt"
	"net/mail"
	"regexp"
)

// Notification channels. A user lists an address per channel in
// UserPreferences.Contacts; surfalert sends on every channel it has a sender for.
const (
	ChannelTelegram = "telegram"
	ChannelEmail    = "email"
	ChannelSMS      = "sms"
)

var (
	// A Telegram chat id is a number (negative for groups), or @username for public channels.
	telegramChatID = regexp.MustCompile(`^(-?\d{1,20}|@[A-Za-z0-9_]{5,32})$`)
	// E.164: a plus sign, then up to 15 digits with no leading zero.
	e164 = regexp.MustCompile(`^\+[1-9]\d{6,14}$`)
)

// ValidateContact checks that addr is well formed for channel.
func ValidateContact(channel, addr string) error {
	switch channel {
	case ChannelTelegram:
		if !telegramChatID.MatchString(addr) {
			return fmt.Errorf("contacts.telegram must be a numeric chat id or @channel, got %q", addr)
		}
	case ChannelEmail:
		parsed, err := mail.ParseAddress(addr)
		if err != nil || parsed.Address != addr {
			return fmt.Errorf("contacts.email must be a plain address like name@example.com, got %q", addr)
		}
	case ChannelSMS:
		if !e164.MatchString(addr) {
			return fmt.Errorf("contacts.sms must be an E.164 phone number like +15551234567, got %q", addr)
		}
	default:
		return fmt.Errorf("unknown contact channel %q (use telegram, email or sms)", channel)
	}
	return nil
}
