package node

import (
	"context"
	"sort"
	"time"

	"github.com/amenyxia/llbox/internal/api"
	"github.com/amenyxia/llbox/internal/gateway"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/usage"
)

// Shared state (DESIGN §15, phase 16): what every member keeps about the
// whole group so that one computer being down doesn't take its numbers away.

// ---- usage across computers -------------------------------------------------

// remoteUsageRows lists other computers' usage per computer (the usage pages).
func (n *Node) remoteUsageRows(ctx context.Context, keyID string, from, to int) ([]usage.RemoteRow, error) {
	rows, err := n.mesh.RemoteUsageRows(ctx, keyID, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]usage.RemoteRow, len(rows))
	for i, c := range rows {
		out[i] = usage.RemoteRow{Node: c.Node, KeyID: c.KeyID, Target: c.Target, Unit: c.Unit, Day: c.Day, Amount: c.Amount}
	}
	return out, nil
}

// onlineWindow is how recently a computer must have been heard from to count
// as online.
const onlineWindow = 30 * time.Second

// computers lists this computer and every computer of the group, with how
// fresh its shared numbers are.
func (n *Node) computers(ctx context.Context) []api.Computer {
	now := time.Now()
	asOf := n.mesh.CounterAsOf(ctx)
	out := []api.Computer{{
		ID: n.mesh.ID.ID, Name: n.Config.Node.Name, Self: true, Role: mesh.RoleMember, Online: true,
		AsOf: now.UnixMilli(), LastSeen: now.UnixMilli(),
	}}
	peers, err := n.mesh.Peers(ctx)
	if err != nil {
		return out
	}
	for _, p := range peers {
		c := api.Computer{ID: p.ID, Name: p.Name, Role: p.Role, Removed: p.RevokedAt != nil, AsOf: asOf[p.ID]}
		if p.LastSeen != nil {
			c.LastSeen = *p.LastSeen
			c.Online = p.RevokedAt == nil && now.UnixMilli()-*p.LastSeen < onlineWindow.Milliseconds()
		}
		out = append(out, c)
	}
	sort.SliceStable(out[1:], func(i, j int) bool { return out[1+i].Name < out[1+j].Name })
	return out
}

// ---- hourly rollups ---------------------------------------------------------

// rollupLoop writes each hour's request statistics down once, when the hour
// is over, and keeps old numbers pruned. On shutdown it writes the hour in
// progress too, so a restart loses nothing (the pieces of an hour add up).
func (n *Node) rollupLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	lastPrune := time.Time{}
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			n.writeRollups(fctx, n.gw.Metrics().TakeAll())
			cancel()
			return
		case <-t.C:
			n.writeRollups(ctx, n.gw.Metrics().CloseHours())
			if time.Since(lastPrune) > time.Hour {
				lastPrune = time.Now()
				n.pruneShared(ctx)
			}
		}
	}
}

func (n *Node) pruneShared(ctx context.Context) {
	if err := n.mesh.Prune(ctx); err != nil && ctx.Err() == nil {
		n.Log.Warn("prune shared numbers", "err", err)
	}
	if err := n.meter.Prune(ctx, mesh.CounterRetentionDays); err != nil && ctx.Err() == nil {
		n.Log.Warn("prune usage", "err", err)
	}
}

// rollupOf turns a finished bucket into the record that is shared.
func (n *Node) rollupOf(b gateway.Bucket) mesh.Rollup {
	c := b.Computer
	if c == "" {
		c = n.mesh.ID.ID
	}
	return mesh.Rollup{
		Hour: b.Hour, Part: n.started.Unix(), Computer: c, Target: b.Target,
		Requests: b.Requests, Errors: b.Errors, TokensIn: b.TokensIn, TokensOut: b.TokensOut, TokensCached: b.TokensCach,
		LatencyMS: b.LatencyMS, LatencyN: b.LatencyN, TTFTMS: b.TTFTMS, TTFTN: b.TTFTN,
		PPSum: b.PPSum, PPN: b.PPN, TGSum: b.TGSum, TGN: b.TGN, BusySeconds: b.BusySeconds,
	}
}

func (n *Node) writeRollups(ctx context.Context, buckets []gateway.Bucket) {
	if len(buckets) == 0 {
		return
	}
	rows := make([]mesh.Rollup, len(buckets))
	for i, b := range buckets {
		rows[i] = n.rollupOf(b)
	}
	if err := n.mesh.AddRollups(ctx, rows); err != nil {
		n.Log.Warn("saving hourly request numbers", "err", err)
	}
}

// requestStats adds up the request statistics of the last hours hours
// (closed hours from the shared rollups, the hour in progress from this
// computer's live numbers). computer "" or "all" is the whole group.
func (n *Node) requestStats(ctx context.Context, hours int, computer string) (any, error) {
	if hours < 1 {
		hours = 24
	}
	if hours > mesh.RollupRetentionDays*24 {
		hours = mesh.RollupRetentionDays * 24
	}
	if computer == "all" {
		computer = ""
	}
	cur := time.Now().Unix() / 3600
	from := cur - int64(hours) + 1
	rolls, err := n.mesh.Rollups(ctx, from, cur, computer)
	if err != nil {
		return nil, err
	}
	for _, b := range n.gw.Metrics().Live() {
		if r := n.rollupOf(b); r.Hour >= from && (computer == "" || r.Computer == computer) {
			r.Origin = n.mesh.ID.ID
			rolls = append(rolls, r)
		}
	}
	return api.BuildRequestStats(rolls, hours, computer, n.computers(ctx)), nil
}
