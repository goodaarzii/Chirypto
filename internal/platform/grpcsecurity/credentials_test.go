package grpcsecurity

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	marketdatav1 "github.com/goodaarzii/Chirypto/api/proto/marketdata/v1"
	"github.com/goodaarzii/Chirypto/internal/platform/config"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/test/bufconn"
)

func TestMutualTLSAuthenticatesClientAndServer(t *testing.T) {
	serverFiles, clientFiles, caPEM := testTLSFiles(t)
	serverCredentials, err := ServerCredentials(serverFiles)
	if err != nil {
		t.Fatalf("load server credentials: %v", err)
	}
	clientCredentials, err := ClientCredentials(clientFiles)
	if err != nil {
		t.Fatalf("load client credentials: %v", err)
	}

	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer(grpc.Creds(serverCredentials))
	marketdatav1.RegisterMarketDataServiceServer(server, &secureMarketDataServer{})
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})

	connection := dialTLS(t, listener, clientCredentials)
	response, err := marketdatav1.NewMarketDataServiceClient(connection).GetOverview(context.Background(), &marketdatav1.GetOverviewRequest{QuoteCurrency: "USD"})
	if err != nil {
		t.Fatalf("mutual TLS gRPC request: %v", err)
	}
	if response.GetCanonicalAssetCount() != 1 {
		t.Fatalf("canonical asset count = %d, want 1", response.GetCanonicalAssetCount())
	}

	serverRoots := x509.NewCertPool()
	if !serverRoots.AppendCertsFromPEM(caPEM) {
		t.Fatal("load test server CA")
	}
	unauthenticatedCredentials := credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    serverRoots,
		ServerName: "marketdata.internal",
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	unauthenticatedConnection, dialErr := grpc.DialContext(ctx, "passthrough:///marketdata.internal:9090",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(unauthenticatedCredentials), grpc.WithAuthority("marketdata.internal"), grpc.WithBlock())
	if dialErr == nil {
		t.Cleanup(func() {
			_ = unauthenticatedConnection.Close()
		})
		_, err = marketdatav1.NewMarketDataServiceClient(unauthenticatedConnection).GetOverview(ctx, &marketdatav1.GetOverviewRequest{QuoteCurrency: "USD"})
		if err == nil {
			t.Fatal("server accepted a client without a trusted certificate")
		}
	}
}

func TestCredentialLoadRejectsIncompleteConfiguration(t *testing.T) {
	if _, err := ClientCredentials(config.GRPCClientTLSConfig{}); err == nil {
		t.Fatal("client accepted incomplete mutual TLS configuration")
	}
	if _, err := ServerCredentials(config.GRPCServerTLSConfig{}); err == nil {
		t.Fatal("server accepted incomplete mutual TLS configuration")
	}
}

type secureMarketDataServer struct {
	marketdatav1.UnimplementedMarketDataServiceServer
}

func (*secureMarketDataServer) GetOverview(context.Context, *marketdatav1.GetOverviewRequest) (*marketdatav1.GetOverviewResponse, error) {
	return &marketdatav1.GetOverviewResponse{CanonicalAssetCount: 1}, nil
}

func dialTLS(t *testing.T, listener *bufconn.Listener, transportCredentials credentials.TransportCredentials) *grpc.ClientConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	connection, err := grpc.DialContext(ctx, "passthrough:///marketdata.internal:9090",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(transportCredentials), grpc.WithAuthority("marketdata.internal"), grpc.WithBlock())
	if err != nil {
		t.Fatalf("dial mTLS gRPC service: %v", err)
	}
	t.Cleanup(func() {
		_ = connection.Close()
	})
	return connection
}

func testTLSFiles(t *testing.T) (config.GRPCServerTLSConfig, config.GRPCClientTLSConfig, []byte) {
	t.Helper()
	now := time.Now()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Chirypto test CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create test CA certificate: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	serverCertificate, serverKey := issueTestCertificate(t, caTemplate, caKey, now, "marketdata.internal", x509.ExtKeyUsageServerAuth, 2)
	clientCertificate, clientKey := issueTestCertificate(t, caTemplate, caKey, now, "public-api", x509.ExtKeyUsageClientAuth, 3)
	directory := t.TempDir()
	caFile := writeTestFile(t, directory, "ca.pem", caPEM)
	serverCertificateFile := writeTestFile(t, directory, "server.pem", serverCertificate)
	serverKeyFile := writeTestFile(t, directory, "server-key.pem", serverKey)
	clientCertificateFile := writeTestFile(t, directory, "client.pem", clientCertificate)
	clientKeyFile := writeTestFile(t, directory, "client-key.pem", clientKey)
	return config.GRPCServerTLSConfig{
			CertificateFile: serverCertificateFile,
			PrivateKeyFile:  serverKeyFile,
			ClientCAFile:    caFile,
		}, config.GRPCClientTLSConfig{
			RootCAFile:      caFile,
			CertificateFile: clientCertificateFile,
			PrivateKeyFile:  clientKeyFile,
		}, caPEM
}

func issueTestCertificate(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, now time.Time, commonName string, usage x509.ExtKeyUsage, serial int64) ([]byte, []byte) {
	t.Helper()
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test certificate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
	}
	if usage == x509.ExtKeyUsageServerAuth {
		template.DNSNames = []string{commonName}
	}
	certificateDER, err := x509.CreateCertificate(rand.Reader, template, ca, &privateKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create test leaf certificate: %v", err)
	}
	privateKeyDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatalf("marshal test private key: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDER}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateKeyDER})
}

func writeTestFile(t *testing.T, directory, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write test TLS file: %v", err)
	}
	return path
}
