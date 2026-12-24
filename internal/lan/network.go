// Package lan provides opt-in primitives for local device pairing and trust.
// It never starts a listener, discovery, or a network scan automatically.
package lan

import (
	"errors"
	"net/netip"
	"strings"

	"downplus/internal/handoff"
)

// Networks lists eligible private IPv4 interfaces using only OS metadata.
func Networks() ([]handoff.Network, error) { return handoff.Networks() }

// ValidateTarget rechecks the selected interface immediately before dialing.
// Dial the returned address, not the original input. No name resolution occurs.
func ValidateTarget(networkID, target string) (netip.AddrPort, error) {
	list, err := Networks()
	if err != nil {
		return netip.AddrPort{}, err
	}
	return validateTarget(list, networkID, target)
}

func validateTarget(list []handoff.Network, networkID, target string) (netip.AddrPort, error) {
	invalid := errors.New("lan: expected a private IPv4 peer and port on the selected network")
	ap, err := netip.ParseAddrPort(target)
	ip := ap.Addr()
	if err != nil || !ip.Is4() || !ip.IsPrivate() || ap.Port() == 0 || ap.String() != target {
		return netip.AddrPort{}, invalid
	}
	var prefix netip.Prefix
	for _, nic := range list {
		if nic.Address == ip.String() {
			return netip.AddrPort{}, invalid
		}
		if nic.ID == networkID {
			// handoff IDs are index:address/bits. Only parse a fresh OS result,
			// never a CIDR supplied by the caller.
			_, cidr, _ := strings.Cut(nic.ID, ":")
			prefix, err = netip.ParsePrefix(cidr)
			if err != nil || prefix.Addr().String() != nic.Address || prefix.Bits() <= 0 {
				return netip.AddrPort{}, invalid
			}
		}
	}
	if !prefix.Contains(ip) {
		return netip.AddrPort{}, invalid
	}
	// Exclude the subnet and directed broadcast addresses except on /31 links.
	if prefix.Bits() < 31 && (ip == prefix.Masked().Addr() || !prefix.Contains(ip.Next())) {
		return netip.AddrPort{}, invalid
	}
	return ap, nil
}
