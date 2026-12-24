package lan

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/ipv4"
)

const (
	discoveryGroup         = "239.255.77.77"
	discoveryPort          = 37941
	discoveryTTL           = 1
	discoveryWindow        = 5 * time.Second
	discoveryReadMax       = 1024
	discoveryMaxCandidates = 32
)

type Candidate struct {
	Address     string `json:"address"`
	Fingerprint string `json:"fingerprint"`
}

type discoveryMessage struct {
	Version     int    `json:"version"`
	Address     string `json:"address"`
	Fingerprint string `json:"fingerprint"`
}

// Announce advertises only while this Pairing has an active incoming listener.
// It sends bounded, short multicast datagrams on the listener's selected NIC.
func (p *Pairing) Announce(ctx context.Context) error {
	if ctx == nil {
		return errors.New("lan: nil announcement context")
	}
	p.mu.Lock()
	a := p.active
	if !p.live(a) || p.status.State != "listening" || a.listener == nil {
		p.mu.Unlock()
		return nil
	}
	link, address := a.link, p.status.Address
	p.mu.Unlock()

	iface, err := selectedInterface(link.id)
	if err != nil {
		return err
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil || ap.Addr() != link.local || ap.Port() == 0 || ap.String() != address {
		return errors.New("lan: invalid listener address")
	}
	msg, err := json.Marshal(discoveryMessage{Version: 1, Address: address, Fingerprint: p.id.Fingerprint()})
	if err != nil {
		return err
	}
	group := netip.MustParseAddr(discoveryGroup)
	ctx, cancel := context.WithTimeout(ctx, discoveryWindow)
	defer cancel()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP(link.local.AsSlice())})
	if err != nil {
		return err
	}
	defer conn.Close()
	packet := ipv4.NewPacketConn(conn)
	if err := packet.SetMulticastInterface(iface); err != nil {
		return err
	}
	if err := packet.SetMulticastTTL(discoveryTTL); err != nil {
		return err
	}
	dest := &net.UDPAddr{IP: net.IP(group.AsSlice()), Port: discoveryPort}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		p.mu.Lock()
		active := p.live(a) && p.active == a && p.status.State == "listening" && a.listener != nil
		p.mu.Unlock()
		if !active || ctx.Err() != nil {
			return nil
		}
		if _, err := conn.WriteToUDP(msg, dest); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-a.ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Discover listens only after an explicit caller request, on the freshly
// selected interface, and never starts or authorizes a pairing.
func Discover(ctx context.Context, networkID string) ([]Candidate, error) {
	if ctx == nil {
		return nil, errors.New("lan: nil discovery context")
	}
	iface, err := selectedInterface(networkID)
	if err != nil {
		return nil, err
	}
	// A multicast datagram is addressed to the group, not the NIC's unicast IP.
	// Join on exactly one interface and independently check the source subnet.
	group := &net.UDPAddr{IP: net.ParseIP(discoveryGroup), Port: discoveryPort}
	conn, err := net.ListenMulticastUDP("udp4", iface, group)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return receiveAnnouncements(ctx, conn, networkID, discoveryWindow, time.Now)
}

func selectedInterface(networkID string) (*net.Interface, error) {
	list, err := Networks()
	if err != nil {
		return nil, err
	}
	for _, nic := range list {
		if nic.ID != networkID {
			continue
		}
		index, _, ok := strings.Cut(networkID, ":")
		if !ok {
			break
		}
		n, err := strconv.Atoi(index)
		if err != nil || n <= 0 {
			break
		}
		iface, err := net.InterfaceByIndex(n)
		if err != nil || iface == nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
			break
		}
		return iface, nil
	}
	return nil, errors.New("lan: selected interface does not support multicast")
}

func receiveAnnouncements(ctx context.Context, conn *net.UDPConn, networkID string, window time.Duration, now func() time.Time) ([]Candidate, error) {
	return receiveWithValidator(ctx, conn, window, now, func(target string) (netip.AddrPort, error) {
		return ValidateTarget(networkID, target)
	})
}

func receiveWithValidator(ctx context.Context, conn *net.UDPConn, window time.Duration, now func() time.Time, validate func(string) (netip.AddrPort, error)) ([]Candidate, error) {
	if ctx == nil || conn == nil || window <= 0 {
		return nil, errors.New("lan: invalid discovery receiver")
	}
	deadline := now().Add(window)
	results := make([]Candidate, 0)
	seen := make(map[Candidate]struct{})
	buf := make([]byte, discoveryReadMax+1)
	stopClose := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-stopClose:
		}
	}()
	defer close(stopClose)
	for {
		if ctx.Err() != nil {
			return results, ctx.Err()
		}
		remaining := deadline.Sub(now())
		if remaining <= 0 {
			return results, nil
		}
		readFor := remaining
		if readFor > 200*time.Millisecond {
			readFor = 200 * time.Millisecond
		}
		if err := conn.SetReadDeadline(now().Add(readFor)); err != nil {
			return results, err
		}
		n, source, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil {
				return results, ctx.Err()
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return results, err
		}
		if n == 0 || n > discoveryReadMax || !source.Addr().Is4() {
			continue
		}
		candidate, ok := decodeAnnouncement(buf[:n])
		if !ok {
			continue
		}
		ap, err := validate(candidate.Address)
		if err != nil || ap.Addr() != source.Addr() {
			continue
		}
		if _, exists := seen[candidate]; exists {
			continue
		}
		seen[candidate] = struct{}{}
		results = append(results, candidate)
		if len(results) >= discoveryMaxCandidates {
			return results, nil
		}
	}
}

func decodeAnnouncement(data []byte) (Candidate, bool) {
	var msg discoveryMessage
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&msg); err != nil || msg.Version != 1 || !validFingerprint(msg.Fingerprint) {
		return Candidate{}, false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return Candidate{}, false
	}
	ap, err := netip.ParseAddrPort(msg.Address)
	if err != nil || !ap.Addr().Is4() || ap.Port() == 0 || ap.String() != msg.Address {
		return Candidate{}, false
	}
	return Candidate{Address: msg.Address, Fingerprint: msg.Fingerprint}, true
}
