package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/node"
	"github.com/amenyxia/llbox/internal/paths"
	"github.com/amenyxia/llbox/internal/store"
)

func settingOf(t *testing.T, dir, key string) string {
	t.Helper()
	db, err := store.Open(context.Background(), paths.In(dir).Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v, err := db.Setting(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

var setupCodeRE = regexp.MustCompile(`[A-Z0-9]{4}(-[A-Z0-9]{4}){3}`)

// startNodeIn starts a node in dir; llbox is its web address.
func startNodeIn(t *testing.T, dir string) (*node.Node, string, *bytes.Buffer) {
	t.Helper()
	llbox := freeAddr(t)
	os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(fmt.Sprintf("node: {name: box}\nlisten: {llbox: %q, gateway: %q}\nmesh: {url: \"http://127.0.0.1:1\"}\n", llbox, freeAddr(t))), 0o600)
	stderr := &bytes.Buffer{}
	n, err := node.Open(context.Background(), dir, "vtest", stderr)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		n.Shutdown(ctx)
	})
	return n, llbox, stderr
}

func httpJSON(t *testing.T, method, url, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// state is a feature's state in the list `llbox features` prints.
func state(out, name string) string {
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == name {
			return f[1]
		}
	}
	return "?"
}

// `llbox init --features advanced` on a computer without an owner stores the
// choice locally; the setup page is pre-selected, and setup applies it unless
// the page says otherwise.
func TestInitFeaturesPreselectSetup(t *testing.T) {
	for _, override := range []string{"", "basic"} {
		base, _ := os.MkdirTemp("", "llb")
		t.Cleanup(func() { os.RemoveAll(base) })
		dir := filepath.Join(base, "d")
		var out bytes.Buffer
		if err := runInit(strings.NewReader(""), &out, false, dir, initOptions{Name: "box", Features: "advanced"}); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		if v := settingOf(t, dir, "setup.features"); v != "advanced" {
			t.Fatalf("stored %q", v)
		}
		if err := runInit(strings.NewReader(""), &out, false, dir, initOptions{Features: "sideways"}); err == nil {
			t.Fatal("a bad --features was accepted")
		}
		_, addr, stderr := startNodeIn(t, dir)
		// The hint is local: it is never published to the group.
		time.Sleep(300 * time.Millisecond)
		db, _ := store.Open(context.Background(), paths.In(dir).Database)
		var published int
		db.QueryRowContext(context.Background(), "SELECT count(*) FROM mesh_records WHERE id LIKE 'setup.%'").Scan(&published)
		db.Close()
		if published != 0 {
			t.Fatal("the setup hint was published")
		}
		st, body := httpJSON(t, "GET", "http://"+addr+"/api/v2/setup", "")
		var s struct {
			Needed   bool
			Features string
		}
		json.Unmarshal([]byte(body), &s)
		if st != 200 || !s.Needed || s.Features != "advanced" {
			t.Fatalf("GET /setup: %d %s", st, body)
		}
		payload := fmt.Sprintf(`{"code":%q,"username":"owner1","password":"correct horse battery"`, setupCodeRE.FindString(stderr.String()))
		want := "on"
		if override != "" {
			payload += `,"features":"` + override + `"`
			want = "off"
		}
		if st, body := httpJSON(t, "POST", "http://"+addr+"/api/v2/setup", payload+"}"); st != 200 {
			t.Fatalf("setup: %d %s", st, body)
		}
		if code, out, errs := exec("features", "--data-dir", dir); code != 0 || state(out, "costs") != want || state(out, "raw_flags") != want {
			t.Fatalf("override=%q: owner's features: %d %s %s", override, code, out, errs)
		}
		if v := settingOf(t, dir, "setup.features"); v != "" {
			t.Fatalf("the hint stayed after setup: %q", v)
		}
	}
}

func TestFeaturesNeedAnOwner(t *testing.T) {
	dir := startNode(t)
	if code, out, errs := exec("features", "--data-dir", dir); code == 0 || !strings.Contains(out+errs, "no owner") {
		t.Fatalf("without an owner: %d %s %s", code, out, errs)
	}
}

func TestInitAsksAboutFeaturesAfterTheName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	var out bytes.Buffer
	// own computer, name, "advanced", then: link? no, UI default, write.
	if err := runInit(strings.NewReader("1\nbox\n2\nn\n1\ny\n"), &out, true, dir, initOptions{}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	name := strings.Index(out.String(), "What should this computer be called?")
	ask := strings.Index(out.String(), "Just the basics, or show advanced features too?")
	if ask < 0 || name < 0 || ask < name || !strings.Contains(out.String(), "Settings → Features") {
		t.Fatalf("the question is missing or out of order:\n%s", out.String())
	}
	if v := settingOf(t, dir, "setup.features"); v != "advanced" {
		t.Fatalf("stored %q", v)
	}
	// A worker isn't asked.
	wdir := filepath.Join(t.TempDir(), "w")
	out.Reset()
	if err := runInit(strings.NewReader(""), &out, false, wdir, initOptions{Name: "vps", Worker: true, Features: "advanced"}); err != nil {
		t.Fatal(err)
	}
	if v := settingOf(t, wdir, "setup.features"); v != "" {
		t.Fatalf("a worker stored a choice: %q", v)
	}
}

func TestFeaturesAndCostCommands(t *testing.T) {
	base, _ := os.MkdirTemp("", "llb")
	t.Cleanup(func() { os.RemoveAll(base) })
	dir := filepath.Join(base, "d")
	os.MkdirAll(dir, 0o700)
	_, addr, stderr := startNodeIn(t, dir)
	code := setupCodeRE.FindString(stderr.String())
	if st, body := httpJSON(t, "POST", "http://"+addr+"/api/v2/setup", fmt.Sprintf(`{"code":%q,"username":"owner1","password":"correct horse battery"}`, code)); st != 200 {
		t.Fatalf("setup: %d %s", st, body)
	}
	// A second account through the console.
	if err := newConsole(dir).do("POST", "/accounts", map[string]string{"username": "bob", "password": "correct horse battery", "role": "viewer", "features": "advanced"}, nil); err != nil {
		t.Fatal(err)
	}

	code2, out, errs := exec("features", "--data-dir", dir)
	if code2 != 0 || !strings.Contains(out, "owner1") || state(out, "costs") != "off" || !strings.Contains(out, "raw_flags") {
		t.Fatalf("list: %d %s %s", code2, out, errs)
	}
	if code2, out, _ = exec("features", "costs", "on", "--data-dir", dir); code2 != 0 || state(out, "costs") != "on" {
		t.Fatalf("on: %d %s", code2, out)
	}
	// bob's are his own.
	if _, out, _ = exec("features", "--account", "bob", "--data-dir", dir); !strings.Contains(out, "bob") || state(out, "linking") != "on" {
		t.Fatalf("bob: %s", out)
	}
	if code2, out, _ = exec("features", "linking", "off", "--account", "bob", "--data-dir", dir); code2 != 0 || state(out, "linking") != "off" || state(out, "costs") != "on" {
		t.Fatalf("bob off: %d %s", code2, out)
	}
	if _, out, _ = exec("features", "--data-dir", dir); state(out, "linking") != "off" || state(out, "costs") != "on" {
		t.Fatalf("owner changed with bob's: %s", out)
	}
	if code2, out, _ = exec("features", "costs", "off", "--data-dir", dir); code2 != 0 || state(out, "costs") != "off" {
		t.Fatalf("off: %d %s", code2, out)
	}
	if code2, _, errs = exec("features", "bogus", "on", "--data-dir", dir); code2 == 0 || !strings.Contains(errs, "unknown feature") {
		t.Fatalf("bogus: %d %s", code2, errs)
	}
	if code2, _, errs = exec("features", "costs", "maybe", "--data-dir", dir); code2 == 0 || !strings.Contains(errs, "usage") {
		t.Fatalf("maybe: %d %s", code2, errs)
	}
	if code2, _, _ = exec("features", "--account", "nobody", "--data-dir", dir); code2 == 0 {
		t.Fatal("unknown account accepted")
	}
	// Setting a cost marks costs as in use.
	if code2, out, errs = exec("cost", "box", "1.5/h", "--data-dir", dir); code2 != 0 || !strings.Contains(out, "1.5 per hour") {
		t.Fatalf("cost: %d %s %s", code2, out, errs)
	}
	if _, out, _ = exec("features", "--data-dir", dir); !strings.Contains(out, "in use") {
		t.Fatalf("costs should be in use: %s", out)
	}
	if code2, out, errs = exec("cost", "box", "--watts", "400", "--kwh", "0.25", "--data-dir", dir); code2 != 0 || !strings.Contains(out, "0.1 per hour") {
		t.Fatalf("watts: %d %s %s", code2, out, errs)
	}
	if code2, out, errs = exec("cost", "box", "--clear", "--data-dir", dir); code2 != 0 || !strings.Contains(out, "Removed") {
		t.Fatalf("clear: %d %s %s", code2, out, errs)
	}
	for _, bad := range [][]string{{"cost"}, {"cost", "box"}, {"cost", "box", "cheap"}, {"cost", "box", "-3/h"}, {"cost", "nobody", "1/h"}} {
		if code2, _, _ := exec(append(bad, "--data-dir", dir)...); code2 == 0 {
			t.Errorf("%v accepted", bad)
		}
	}
}
