package ca

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"net"
	"strings"
	"time"
)

// leafValidity stays below 398 days, the most that browsers accept.
const leafValidity = 397 * 24 * time.Hour

// maxLeaves limits the memory for certificates.
const maxLeaves = 1000

// GetCert returns the certificate that the proxy shows to a client for host,
// which is a name or an IP address. It is made on first use and then reused.
func (c *CA) GetCert(host string) (*tls.Certificate, error) {
	// Names are not case-sensitive, and "example.com." is the same host.
	host = strings.ToLower(strings.TrimSuffix(host, "."))

	// Signing takes well under a millisecond, so it can happen under the lock.
	// This way, parallel connections to a new host all get the same leaf.
	c.mu.Lock()
	defer c.mu.Unlock()
	if leaf, ok := c.leaves[host]; ok {
		return leaf, nil
	}
	leaf, err := c.signLeaf(host)
	if err != nil {
		return nil, fmt.Errorf("make a certificate for %q: %w", host, err)
	}
	if len(c.leaves) >= maxLeaves {
		// Starting over is simpler than finding the least used leaf, and costs
		// little because leaves are so cheap to make again.
		clear(c.leaves)
	}
	c.leaves[host] = leaf
	return leaf, nil
}

func (c *CA) signLeaf(host string) (*tls.Certificate, error) {
	serial, err := newSerial()
	if err != nil {
		return nil, err
	}
	start := time.Now().Add(-clockSkew)
	end := start.Add(leafValidity)
	if end.After(c.root.NotAfter) {
		end = c.root.NotAfter // a leaf is worthless once its root has expired
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		// The host is not in here, because clients only look at the names
		// below, and a CommonName cannot hold more than 64 characters.
		Subject:               pkix.Name{Organization: []string{"trafficmcp"}},
		NotBefore:             start,
		NotAfter:              end,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, // states that this is not a CA
	}
	if ip := net.ParseIP(host); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{host}
	}

	der, err := x509.CreateCertificate(rand.Reader, template, c.root, &c.leafKey.PublicKey, c.rootKey)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  c.leafKey,
		Leaf:        leaf, // saves the TLS code from parsing it per connection
	}, nil
}
