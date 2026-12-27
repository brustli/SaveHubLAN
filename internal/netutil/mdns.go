package netutil

import (
	"context"
	"encoding/binary"
	"log"
	"net"
	"strings"
	"sync"
)

const (
	mdnsMulticastAddr = "224.0.0.251:5353"
	dnsTypeA          = 1
	dnsTypePTR        = 12
	dnsTypeTXT        = 16
	dnsTypeSRV        = 33
	dnsTypeANY        = 255
	dnsClassIN        = 1
	dnsCacheFlush     = 0x8000
)

// MDNSResponder is a lightweight RFC 6762 mDNS responder bound exclusively to filtered
// physical LAN interfaces so VPN/TUN adapters never pollute savehub.local resolution.
type MDNSResponder struct {
	hostname string
	port     int
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// StartMDNS launches background mDNS listeners on detected physical LAN interfaces.
// Failures (e.g. port 5353 blocked) are non-fatal and logged cleanly.
func StartMDNS(ctx context.Context, hostname string, port int) *MDNSResponder {
	host := strings.ToLower(strings.TrimSpace(hostname))
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		host = "savehub.local"
	}
	if !strings.HasSuffix(host, ".local") {
		host += ".local"
	}

	mctx, cancel := context.WithCancel(ctx)
	r := &MDNSResponder{
		hostname: host,
		port:     port,
		cancel:   cancel,
	}

	lanAddrs := DetectPhysicalLANAddresses(port)
	if len(lanAddrs) == 0 {
		log.Printf("[mdns] no physical LAN interfaces detected; skipping mDNS for %s", host)
		return r
	}

	ifaces, err := net.Interfaces()
	if err != nil {
		return r
	}
	ifaceByName := make(map[string]net.Interface, len(ifaces))
	for _, ifc := range ifaces {
		ifaceByName[ifc.Name] = ifc
	}

	seenIface := make(map[string]bool)
	for _, la := range lanAddrs {
		if seenIface[la.Interface] {
			continue
		}
		seenIface[la.Interface] = true
		ifc, ok := ifaceByName[la.Interface]
		if !ok {
			continue
		}
		ip4 := net.ParseIP(la.IP).To4()
		if ip4 == nil {
			continue
		}
		r.wg.Add(1)
		go r.serveInterface(mctx, ifc, ip4)
	}
	return r
}

// Close shuts down all mDNS listeners.
func (r *MDNSResponder) Close() {
	if r == nil {
		return
	}
	if r.cancel != nil {
		r.cancel()
	}
	r.wg.Wait()
}

func (r *MDNSResponder) serveInterface(ctx context.Context, ifc net.Interface, ip4 net.IP) {
	defer r.wg.Done()

	groupAddr, err := net.ResolveUDPAddr("udp4", mdnsMulticastAddr)
	if err != nil {
		return
	}
	conn, err := net.ListenMulticastUDP("udp4", &ifc, groupAddr)
	if err != nil {
		log.Printf("[mdns] skipped interface %s (%s): %v", ifc.Name, ip4.String(), err)
		return
	}
	defer conn.Close()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	log.Printf("[mdns] advertising %s -> %s:%d on %s", r.hostname, ip4.String(), r.port, ifc.Name)

	buf := make([]byte, 1500)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			return
		}
		if n < 12 {
			continue
		}
		pkt := buf[:n]
		flags := binary.BigEndian.Uint16(pkt[2:4])
		if flags&0x8000 != 0 {
			// Ignore responses; only answer queries.
			continue
		}
		qdCount := int(binary.BigEndian.Uint16(pkt[4:6]))
		if qdCount == 0 {
			continue
		}

		offset := 12
		wantA := false
		wantHTTP := false
		for i := 0; i < qdCount && offset < n; i++ {
			qname, nextOff, ok := decodeDNSName(pkt, offset)
			if !ok || nextOff+4 > n {
				break
			}
			qtype := binary.BigEndian.Uint16(pkt[nextOff : nextOff+2])
			offset = nextOff + 4

			lowerName := strings.ToLower(strings.TrimSuffix(qname, "."))
			if lowerName == r.hostname && (qtype == dnsTypeA || qtype == dnsTypeANY) {
				wantA = true
			}
			if lowerName == "_http._tcp.local" && (qtype == dnsTypePTR || qtype == dnsTypeANY) {
				wantHTTP = true
			}
		}

		if !wantA && !wantHTTP {
			continue
		}

		resp := r.buildResponse(ip4, wantA, wantHTTP)
		if len(resp) > 0 {
			_, _ = conn.WriteToUDP(resp, groupAddr)
			if src != nil && src.Port != 5353 {
				_, _ = conn.WriteToUDP(resp, src)
			}
		}
	}
}

func (r *MDNSResponder) buildResponse(ip4 net.IP, includeA, includeHTTP bool) []byte {
	var answers [][]byte
	serviceInstance := "SaveHub LAN._http._tcp.local"

	if includeHTTP {
		// PTR _http._tcp.local -> SaveHub LAN._http._tcp.local
		rdata := encodeDNSName(serviceInstance)
		answers = append(answers, buildRR("_http._tcp.local", dnsTypePTR, dnsClassIN, 120, rdata))

		// SRV SaveHub LAN._http._tcp.local -> port, hostname
		srv := make([]byte, 6)
		binary.BigEndian.PutUint16(srv[4:6], uint16(r.port))
		srv = append(srv, encodeDNSName(r.hostname)...)
		answers = append(answers, buildRR(serviceInstance, dnsTypeSRV, dnsClassIN|dnsCacheFlush, 120, srv))

		// TXT path=/
		txt := []byte{6, 'p', 'a', 't', 'h', '=', '/'}
		answers = append(answers, buildRR(serviceInstance, dnsTypeTXT, dnsClassIN|dnsCacheFlush, 120, txt))
		includeA = true
	}

	if includeA {
		answers = append(answers, buildRR(r.hostname, dnsTypeA, dnsClassIN|dnsCacheFlush, 120, ip4[:4]))
	}

	if len(answers) == 0 {
		return nil
	}
	pkt := make([]byte, 12)
	binary.BigEndian.PutUint16(pkt[2:4], 0x8400) // Standard query response, Authoritative
	binary.BigEndian.PutUint16(pkt[6:8], uint16(len(answers)))
	for _, ans := range answers {
		pkt = append(pkt, ans...)
	}
	return pkt
}

func buildRR(name string, rrType, rrClass uint16, ttl uint32, rdata []byte) []byte {
	var rr []byte
	rr = append(rr, encodeDNSName(name)...)
	hdr := make([]byte, 10)
	binary.BigEndian.PutUint16(hdr[0:2], rrType)
	binary.BigEndian.PutUint16(hdr[2:4], rrClass)
	binary.BigEndian.PutUint32(hdr[4:8], ttl)
	binary.BigEndian.PutUint16(hdr[8:10], uint16(len(rdata)))
	rr = append(rr, hdr...)
	rr = append(rr, rdata...)
	return rr
}

func encodeDNSName(name string) []byte {
	clean := strings.Trim(name, ".")
	if clean == "" {
		return []byte{0}
	}
	parts := strings.Split(clean, ".")
	out := make([]byte, 0, len(clean)+2)
	for _, p := range parts {
		if len(p) == 0 || len(p) > 63 {
			continue
		}
		out = append(out, byte(len(p)))
		out = append(out, []byte(p)...)
	}
	out = append(out, 0)
	return out
}

func decodeDNSName(pkt []byte, offset int) (string, int, bool) {
	var labels []string
	origNext := -1
	jumped := false
	for steps := 0; steps < 64 && offset < len(pkt); steps++ {
		l := int(pkt[offset])
		if l == 0 {
			if !jumped {
				origNext = offset + 1
			}
			return strings.Join(labels, "."), origNext, true
		}
		if l&0xC0 == 0xC0 {
			if offset+1 >= len(pkt) {
				return "", 0, false
			}
			ptr := int(binary.BigEndian.Uint16(pkt[offset:offset+2]) & 0x3FFF)
			if !jumped {
				origNext = offset + 2
				jumped = true
			}
			offset = ptr
			continue
		}
		offset++
		if offset+l > len(pkt) {
			return "", 0, false
		}
		labels = append(labels, string(pkt[offset:offset+l]))
		offset += l
	}
	return "", 0, false
}
