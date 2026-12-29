package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteCertificateCreatesLocalhostTLSKeyPair(t *testing.T) {
	directory := t.TempDir()
	certPath := filepath.Join(directory, "tls.crt")
	keyPath := filepath.Join(directory, "tls.key")
	if err := writeCertificate(certPath, keyPath); err != nil {
		t.Fatalf("write certificate: %v", err)
	}

	certificatePEM, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatalf("read certificate: %v", err)
	}
	certificateBlock, _ := pem.Decode(certificatePEM)
	if certificateBlock == nil || certificateBlock.Type != "CERTIFICATE" {
		t.Fatal("certificate PEM block is missing")
	}
	certificate, err := x509.ParseCertificate(certificateBlock.Bytes)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	if err := certificate.VerifyHostname("localhost"); err != nil {
		t.Fatalf("verify localhost SAN: %v", err)
	}
	if certificate.IsCA {
		t.Fatal("local ingress certificate must not be a certificate authority")
	}

	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("read private key: %v", err)
	}
	if _, err := tls.X509KeyPair(certificatePEM, keyPEM); err != nil {
		t.Fatalf("load TLS key pair: %v", err)
	}
}
