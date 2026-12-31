package web

import (
	"fmt"
	"html/template"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
)

// Funcs are the functions every page template may call.
var Funcs = template.FuncMap{
	"date":     date,
	"datetime": DateTime,
	"ago":      func(t *timestamppb.Timestamp) string { return ago(time.Now(), t) },
	"device":   Device,
}

// DateTime formats a time to the minute, such as "27 Dec 2026 14:05 UTC",
// in UTC: the server does not know the reader's time zone.
func DateTime(t time.Time) string {
	return t.UTC().Format("2 Jan 2006 15:04 MST")
}

// date formats a time as a day, such as "27 Dec 2026", in UTC: the server
// does not know the reader's time zone. It returns "" for no time.
func date(t *timestamppb.Timestamp) string {
	if t == nil {
		return ""
	}
	return t.AsTime().UTC().Format("2 Jan 2006")
}

// ago says how long before now t was, such as "3 hours ago", which reads
// the same in every time zone. It returns "never" for no time.
func ago(now time.Time, t *timestamppb.Timestamp) string {
	if t == nil {
		return "never"
	}
	d := now.Sub(t.AsTime())
	unit := func(n int64, name string) string {
		if n == 1 {
			return "1 " + name + " ago"
		}
		return fmt.Sprintf("%d %ss ago", n, name)
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return unit(int64(d/time.Minute), "minute")
	case d < 24*time.Hour:
		return unit(int64(d/time.Hour), "hour")
	case d < 60*24*time.Hour:
		return unit(int64(d/(24*time.Hour)), "day")
	}
	return "on " + date(t)
}

// Device describes the browser and system a User-Agent header names, such
// as "Firefox on macOS", so people can tell their sessions apart. It
// returns the header itself, shortened, when it names neither.
func Device(userAgent string) string {
	if userAgent == "" {
		return "Unknown device"
	}
	browser := firstMatch(userAgent, [][2]string{
		{"Edg/", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"Chrome/", "Chrome"},
		{"CriOS/", "Chrome"}, {"FxiOS/", "Firefox"}, {"Safari/", "Safari"}, {"curl/", "curl"},
	})
	system := firstMatch(userAgent, [][2]string{
		{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Windows", "Windows"},
		{"Mac OS X", "macOS"}, {"Macintosh", "macOS"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"},
	})
	switch {
	case browser != "" && system != "":
		return browser + " on " + system
	case browser != "":
		return browser
	case system != "":
		return system
	}
	if r := []rune(userAgent); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return userAgent
}

// firstMatch returns the name of the first of pairs whose marker is in s.
func firstMatch(s string, pairs [][2]string) string {
	for _, p := range pairs {
		if strings.Contains(s, p[0]) {
			return p[1]
		}
	}
	return ""
}
