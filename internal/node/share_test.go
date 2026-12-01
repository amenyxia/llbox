package node

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/share"
)

// Share links are the one unauthenticated content route: reachable even
// when admin_allow excludes the client, rate limited, and recorded in the
// request history without their token.
func TestShareLinkRoute(t *testing.T) {
	n, llbox, _, _ := startNode(t, "network: {admin_allow: [\"10.0.0.0/8\"]}\n")
	ctx := context.Background()
	rec, token, err := n.shares.Create(ctx, share.CreateParams{
		Kind: "recipe", Title: "demo", Blob: []byte(`{"version":1}`), CreatedBy: "acct", TTL: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + llbox

	status, _, body := httpDo(t, "GET", base+"/s/"+token, map[string]string{"Accept": "application/json"}, "")
	if status != 200 || string(body) != `{"version":1}` {
		t.Fatalf("raw fetch: %d %s", status, body)
	}
	status, _, body = httpDo(t, "GET", base+"/s/"+token, map[string]string{"Accept": "text/html"}, "")
	if status != 200 || !strings.Contains(string(body), "demo") {
		t.Fatalf("landing: %d %s", status, body)
	}
	if status, _, _ := httpDo(t, "GET", base+"/api/v2/setup", nil, ""); status != 403 {
		t.Fatalf("admin_allow should still block the API: %d", status)
	}
	// Dot-segments can't smuggle an API request through the /s/ exemption.
	if status, _, _ := httpDo(t, "GET", base+"/s/../api/v2/setup", nil, ""); status == 200 {
		t.Fatalf("exemption bypass: %d", status)
	}

	if err := n.history.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	es, err := n.history.Query(ctx, historyQueryAll())
	if err != nil {
		t.Fatal(err)
	}
	var seen int
	for _, e := range es {
		if strings.Contains(e.Path, token) || strings.Contains(e.Target, token) || strings.Contains(e.Summary, token) {
			t.Fatalf("token leaked into history: %+v", e)
		}
		if e.Path == "/s/{token}" && e.Target == rec.ID {
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("share requests in history: %d of 2 (%d entries)", seen, len(es))
	}
}

func TestCatalogSettingRoundTrip(t *testing.T) {
	n, _, _, _ := startNode(t, "")
	ctx := context.Background()
	if got := n.catalogURLs(ctx); len(got) != 0 {
		t.Fatalf("default catalogs: %v", got)
	}
	if err := n.saveCatalogURLs(ctx, []string{"https://example.com/index.yaml"}); err != nil {
		t.Fatal(err)
	}
	if got := n.catalogURLs(ctx); len(got) != 1 || got[0] != "https://example.com/index.yaml" {
		t.Fatalf("saved catalogs: %v", got)
	}
	if err := n.saveCatalogURLs(ctx, []string{}); err != nil {
		t.Fatal(err)
	}
	if got := n.catalogURLs(ctx); len(got) != 0 {
		t.Fatalf("cleared catalogs: %v", got)
	}
}
