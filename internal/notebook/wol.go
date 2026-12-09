package notebook

import (
	"bytes"
	"fmt"
	"net"
)

// MagicPacket builds a Wake-on-LAN packet: 6×0xFF followed by the MAC 16×.
func MagicPacket(mac string) ([]byte, error) {
	hw, err := net.ParseMAC(mac)
	if err != nil {
		return nil, fmt.Errorf("wol: %w", err)
	}
	if len(hw) != 6 {
		return nil, fmt.Errorf("wol: %q is not a 6-byte MAC", mac)
	}
	p := bytes.Repeat([]byte{0xFF}, 6)
	for range 16 {
		p = append(p, hw...)
	}
	return p, nil
}

// Wake sends a magic packet for mac to broadcast (host or host:port; default
// 255.255.255.255:9). Run from JODA, on the notebook's LAN.
func Wake(mac, broadcast string) error {
	p, err := MagicPacket(mac)
	if err != nil {
		return err
	}
	if broadcast == "" {
		broadcast = "255.255.255.255"
	}
	if _, _, err := net.SplitHostPort(broadcast); err != nil {
		broadcast = net.JoinHostPort(broadcast, "9")
	}
	addr, err := net.ResolveUDPAddr("udp4", broadcast)
	if err != nil {
		return fmt.Errorf("wol: resolve %s: %w", broadcast, err)
	}
	// Go enables SO_BROADCAST on UDP sockets by default.
	conn, err := net.DialUDP("udp4", nil, addr)
	if err != nil {
		return fmt.Errorf("wol: dial %s: %w", broadcast, err)
	}
	defer conn.Close()
	if _, err := conn.Write(p); err != nil {
		return fmt.Errorf("wol: send: %w", err)
	}
	return nil
}
