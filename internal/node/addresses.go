package node

import (
	"context"
	"net"
	"strings"

	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/netaddr"
)

// NetPublicURLKey is the replicated setting holding the public address of
// the whole group of linked computers.
const NetPublicURLKey = "network.public_url"

// MeshAddresses are the addresses other computers may use to reach this
// one, preferred first. They can change while the node runs.
func (n *Node) MeshAddresses() []string {
	if a := n.meshAddrs.Load(); a != nil {
		return append([]string(nil), *a...)
	}
	return n.Config.MeshAddresses()
}

// listenPort is the port of the llbox listen address.
func (n *Node) listenPort() string {
	_, p, err := net.SplitHostPort(n.Config.Listen.Llbox)
	if err != nil {
		return netaddr.DefaultPort
	}
	return p
}

// SetMeshAddresses saves the addresses other computers use to reach this
// one (config mesh.addresses) and applies them at once: the record other
// computers hold for this one is re-stamped, so it replicates. Bare IPs and
// host names get the llbox port. An empty list clears them (then
// network.public_url, if set, is the only address). It returns the cleaned
// list.
func (n *Node) SetMeshAddresses(ctx context.Context, in []string) ([]string, error) {
	port := n.listenPort()
	var norm []string
	for _, a := range in {
		if strings.TrimSpace(a) == "" {
			continue
		}
		v, err := netaddr.Normalize(a, port)
		if err != nil {
			return nil, err
		}
		norm = append(norm, v)
	}
	list, err := mesh.CleanAddresses(norm)
	if err != nil {
		return nil, err
	}
	edits := []config.Edit{{Path: []string{"mesh", "addresses"}, Value: list}}
	if n.Config.Mesh.URL != "" {
		// The older single address would be shadowed; keep the file honest.
		edits = append(edits, config.Edit{Path: []string{"mesh", "url"}, Value: ""})
	}
	if err := config.SetMany(n.Layout.Config, edits...); err != nil {
		return nil, err
	}
	eff := list
	if len(eff) == 0 && n.Config.Network.PublicURL != "" {
		eff = []string{n.Config.Network.PublicURL}
	}
	n.meshAddrs.Store(&eff)
	n.Log.Info("addresses other computers use for this one changed", "addresses", eff)
	if err := n.mesh.AddressesChanged(ctx); err != nil {
		return list, err
	}
	n.events.Publish("mesh.changed", nil)
	return list, nil
}

// NetPublicURL is the group-wide public address ("" = none).
func (n *Node) NetPublicURL(ctx context.Context) string {
	v, _ := n.db.Setting(ctx, NetPublicURLKey)
	return v
}

// SetNetPublicURL stores the group-wide public address and replicates it.
// An empty value clears it.
func (n *Node) SetNetPublicURL(ctx context.Context, u string) error {
	if u = strings.TrimSpace(u); u != "" {
		v, err := config.CheckPublicURL(u)
		if err != nil {
			return err
		}
		u = v
	}
	if err := n.db.SetSetting(ctx, NetPublicURLKey, u); err != nil {
		return err
	}
	return n.mesh.Records.Capture(ctx, "setting", NetPublicURLKey)
}
