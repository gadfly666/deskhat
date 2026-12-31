package main

import (
	"testing"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/gitconfig"
	"github.com/gadfly666/deskhat/internal/service"
)

func TestChooseClientID(t *testing.T) {
	const (
		glabID = "41d48f9422ebd655dd9cf2947d6979681dfaddc6d0c56f7628f6ada59559af1e"
		ghID   = "178c6fc778ccc68e1d6a"
	)
	cases := []struct {
		name, service, host, flag, remembered string
		want                                  string
		own                                   bool
	}{
		{"gitlab.com built-in", "gitlab", "gitlab.com", "", "", glabID, false},
		{"github.com built-in", "github", "github.com", "", "", ghID, false},
		{"remembered beats built-in", "gitlab", "gitlab.com", "", "mine", "mine", true},
		{"flag beats remembered", "github", "github.com", "flag", "mine", "flag", true},
		{"self-hosted GitLab has none", "gitlab", "gitlab.example.com", "", "", "", false},
		{"GitHub Enterprise has none", "github", "github.example.com", "", "", "", false},
		{"another port is another host", "gitlab", "gitlab.com:8443", "", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("GIT_CONFIG_GLOBAL", t.TempDir()+"/gitconfig")
			adapter, _ := service.Lookup(c.service)
			base, err := account.ParseBase(c.host)
			if err != nil {
				t.Fatal(err)
			}
			if c.remembered != "" {
				if err := gitconfig.Global().Set(clientIDKey(base), c.remembered); err != nil {
					t.Fatal(err)
				}
			}
			id, own, err := chooseClientID(c.flag, adapter, base)
			if err != nil || id != c.want || own != c.own {
				t.Errorf("got %q, own %v, err %v; want %q, own %v", id, own, err, c.want, c.own)
			}
		})
	}
}
