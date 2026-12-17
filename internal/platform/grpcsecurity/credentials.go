package grpcsecurity

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"

	"github.com/goodaarzii/Chirypto/internal/platform/config"
	"google.golang.org/grpc/credentials"
)

func ClientCredentials(files config.GRPCClientTLSConfig) (credentials.TransportCredentials, error) {
	if !files.Enabled() {
		return nil, errors.New("gRPC client mutual TLS files are incomplete")
	}
	caPEM, err := os.ReadFile(files.RootCAFile)
	if err != nil {
		return nil, fmt.Errorf("read gRPC server CA: %w", err)
	}
	rootCAs := x509.NewCertPool()
	if !rootCAs.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("gRPC server CA file contains no certificates")
	}
	certificate, err := tls.LoadX509KeyPair(files.CertificateFile, files.PrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("load gRPC client certificate and key: %w", err)
	}
	return credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS12,
		RootCAs:      rootCAs,
		Certificates: []tls.Certificate{certificate},
	}), nil
}

func ServerCredentials(files config.GRPCServerTLSConfig) (credentials.TransportCredentials, error) {
	if !files.Enabled() {
		return nil, errors.New("gRPC server mutual TLS files are incomplete")
	}
	clientCAPEM, err := os.ReadFile(files.ClientCAFile)
	if err != nil {
		return nil, fmt.Errorf("read gRPC client CA: %w", err)
	}
	clientCAs := x509.NewCertPool()
	if !clientCAs.AppendCertsFromPEM(clientCAPEM) {
		return nil, errors.New("gRPC client CA file contains no certificates")
	}
	certificate, err := tls.LoadX509KeyPair(files.CertificateFile, files.PrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("load gRPC server certificate and key: %w", err)
	}
	return credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{certificate},
		ClientCAs:    clientCAs,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}), nil
}
