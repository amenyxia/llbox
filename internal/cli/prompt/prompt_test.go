package prompt

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestAsk(t *testing.T) {
	var out bytes.Buffer
	p := New(strings.NewReader("\n  bob \n"), &out)
	if v, _ := p.Ask("Name", "box"); v != "box" {
		t.Fatalf("default: %q", v)
	}
	if v, _ := p.Ask("Name", "box"); v != "bob" {
		t.Fatalf("typed: %q", v)
	}
	if _, err := p.Ask("Name", ""); !errors.Is(err, ErrNoInput) {
		t.Fatalf("eof: %v", err)
	}
	if !strings.Contains(out.String(), "Name [box]: ") {
		t.Fatalf("prompt: %q", out.String())
	}
}

func TestChoose(t *testing.T) {
	var out bytes.Buffer
	p := New(strings.NewReader("9\nx\n2\n\n"), &out)
	i, err := p.Choose("Pick", []string{"a", "b", "c"}, 0)
	if err != nil || i != 1 {
		t.Fatalf("got %d %v", i, err)
	}
	if !strings.Contains(out.String(), "2) b") || strings.Count(out.String(), "Please type a number") != 2 {
		t.Fatalf("out: %q", out.String())
	}
	if i, _ := p.Choose("Pick", []string{"a", "b"}, 1); i != 1 {
		t.Fatalf("default: %d", i)
	}
}

func TestConfirm(t *testing.T) {
	p := New(strings.NewReader("maybe\nYES\n\nn\n"), &bytes.Buffer{})
	if v, _ := p.Confirm("ok?", false); !v {
		t.Fatal("yes after retry")
	}
	if v, _ := p.Confirm("ok?", true); !v {
		t.Fatal("default true")
	}
	if v, _ := p.Confirm("ok?", true); v {
		t.Fatal("no")
	}
	if _, err := p.Confirm("ok?", true); !errors.Is(err, ErrNoInput) {
		t.Fatal(err)
	}
}
