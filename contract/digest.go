package contract

// ParseDigestAt reads a notify.discord.digest_at, "HH:MM" with two digits each, 00:00 to 23:59: one owner for
// the config check that refuses a slot the writer could not read and for the writer that fires it.
func ParseDigestAt(s string) (hour, minute int, ok bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if s[i] < '0' || s[i] > '9' {
			return 0, 0, false
		}
	}
	hour, minute = int(s[0]-'0')*10+int(s[1]-'0'), int(s[3]-'0')*10+int(s[4]-'0')
	return hour, minute, hour <= 23 && minute <= 59
}

// ChatSettings is the chat sink's digest and alert settings, nil with no chat sink. The writer reads them
// here because the adapter's own name belongs to configuration alone.
func (n ConfigNotify) ChatSettings() *ConfigNotifyDiscord { return n.Discord }
