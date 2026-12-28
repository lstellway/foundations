package flagenv

import (
	"flag"
	"io"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	env := map[string]string{"PM_ADDR": "env:1", "PM_DB": "env.db", "PM_CLIENT_IP_HEADER": "X-Real-IP", "PM_PASSWORDS": "false"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := flags.String("addr", "localhost:8080", "address")
	db := flags.String("db", "", "database")
	header := flags.String("client-ip-header", "", "header")
	passwords := flags.Bool("passwords", true, "passwords")
	url := flags.String("url", "default", "url")
	if err := Parse(flags, "PM_", []string{"-db", "flag.db"}, lookup); err != nil {
		t.Fatal(err)
	}
	if *addr != "env:1" || *db != "flag.db" || *header != "X-Real-IP" || *passwords || *url != "default" {
		t.Errorf("addr %q, db %q, header %q, passwords %v, url %q", *addr, *db, *header, *passwords, *url)
	}
	if u := flags.Lookup("client-ip-header").Usage; !strings.HasSuffix(u, "(env PM_CLIENT_IP_HEADER)") {
		t.Errorf("usage = %q, want it to name the variable", u)
	}
}

func TestParseBadValue(t *testing.T) {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Bool("passwords", true, "passwords")
	err := Parse(flags, "PM_", nil, func(string) (string, bool) { return "maybe", true })
	if err == nil || !strings.Contains(err.Error(), "PM_PASSWORDS") {
		t.Errorf("error = %v, want one naming PM_PASSWORDS", err)
	}
}
