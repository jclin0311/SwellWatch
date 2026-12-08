package shared

import "testing"

func TestValidateContact(t *testing.T) {
	cases := []struct {
		channel, addr string
		ok            bool
	}{
		{ChannelTelegram, "123456789", true},
		{ChannelTelegram, "-1001234567890", true}, // group
		{ChannelTelegram, "@swellwatch", true},
		{ChannelTelegram, "not a chat", false},
		{ChannelEmail, "surfer@example.com", true},
		{ChannelEmail, "Surfer <surfer@example.com>", false}, // display names are not addresses
		{ChannelEmail, "nope", false},
		{ChannelSMS, "+15551234567", true},
		{ChannelSMS, "5551234567", false}, // missing country code
		{"pager", "123", false},
	}
	for _, c := range cases {
		if err := ValidateContact(c.channel, c.addr); (err == nil) != c.ok {
			t.Errorf("ValidateContact(%q, %q) = %v, want ok=%v", c.channel, c.addr, err, c.ok)
		}
	}
}
