package step5_test

import "testing"

const discordTable = `discord = {webhook_url_file = "/faro/discord"}`

// Task 15686 AC-1. [notify.discord] carries the daily digest's slot, its time
// zone, the stuck threshold and the no-runnable-account alert's delay, each
// defaulting when omitted (09:00 Asia/Jerusalem, 96 h, 30 min); a slot that is
// no HH:MM time of day, an unknown zone and a zero threshold are refused.
func TestConfigLoadsTheDigestAndAlertSettings(t *testing.T) {
	src := toml(t, t.TempDir())
	cfg, err := load(t, src)
	check(t, err)
	d := cfg.Notify.Discord
	if d == nil {
		t.Fatal("the fixture's discord table did not load")
	}
	equal(t, d.DigestAt, "09:00")
	equal(t, d.Timezone, "Asia/Jerusalem")
	equal(t, d.StuckAfterH, 96)
	equal(t, d.NoAccountAfterMin, 30)

	set := func(members string) string {
		return replace(t, src, discordTable, `discord = {webhook_url_file = "/faro/discord", `+members+`}`)
	}
	cfg, err = load(t, set(`digest_at = "18:45", timezone = "Europe/Berlin", stuck_after_h = 48, no_account_after_min = 15`))
	check(t, err)
	d = cfg.Notify.Discord
	equal(t, d.DigestAt, "18:45")
	equal(t, d.Timezone, "Europe/Berlin")
	equal(t, d.StuckAfterH, 48)
	equal(t, d.NoAccountAfterMin, 15)
	cfg, err = load(t, set(`digest_at = "00:00", timezone = "UTC"`))
	check(t, err)
	equal(t, cfg.Notify.Discord.DigestAt, "00:00")

	for name, members := range map[string]string{
		"an hour past 23":      `digest_at = "24:00"`,
		"a minute past 59":     `digest_at = "09:60"`,
		"no digits":            `digest_at = "ab:cd"`,
		"no colon":             `digest_at = "09.00"`,
		"one hour digit":       `digest_at = "9:00"`,
		"an unknown zone":      `timezone = "Mars/Olympus_Mons"`,
		"an empty zone":        `timezone = ""`,
		"no stuck hours":       `stuck_after_h = 0`,
		"no alert delay":       `no_account_after_min = 0`,
		"an unknown member":    `digest_channel = "faro"`,
		"a negative threshold": `stuck_after_h = -1`,
	} {
		if _, err := load(t, set(members)); err == nil {
			t.Errorf("[notify.discord] with %s loaded", name)
		}
	}
}
