package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	smokeEmail       = "phase17-smoke@example.invalid"
	smokePasswordEnv = "CHIRYPTO_K8S_SMOKE_PASSWORD"
	smokeCertEnv     = "CHIRYPTO_K8S_SMOKE_TLS_CERT_B64"
	maxResponseBytes = 16 << 10
)

type browserSession struct {
	AccessToken string `json:"access_token"`
}

type browserTicket struct {
	Ticket string `json:"ticket"`
}

func main() {
	baseURL := flag.String("base-url", "https://localhost:8443", "local HTTPS ingress URL")
	flag.Parse()
	password := os.Getenv(smokePasswordEnv)
	certBytes, err := base64.StdEncoding.DecodeString(os.Getenv(smokeCertEnv))
	if err != nil {
		fail(errors.New("local TLS certificate is unavailable"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := runSmoke(ctx, *baseURL, password, certBytes); err != nil {
		fail(err)
	}
	fmt.Println("Authenticated browser WSS handshake passed; its temporary session was revoked.")
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "authenticated WSS smoke check failed: %v\n", err)
	os.Exit(1)
}

func runSmoke(ctx context.Context, baseURL, password string, certPEM []byte) (resultErr error) {
	base, err := parseLocalBaseURL(baseURL)
	if err != nil {
		return err
	}
	if len(password) < 12 {
		return errors.New("local smoke account credential is unavailable")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		return errors.New("local ingress certificate could not be loaded")
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second}
	origin := base.Scheme + "://" + base.Host
	accessToken, err := loginOrRegister(ctx, client, base, origin, password)
	if err != nil {
		return err
	}
	defer func() {
		logoutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := revokeSmokeSession(logoutCtx, client, base, accessToken); err != nil && resultErr == nil {
			resultErr = errors.New("temporary smoke session could not be revoked")
		}
	}()
	ticket, err := issueTicket(ctx, client, base, origin, accessToken)
	if err != nil {
		return err
	}
	wsURL := *base
	wsURL.Scheme = "wss"
	wsURL.Path = "/ws"
	wsURL.RawPath = ""
	wsURL.RawQuery = ""
	wsURL.Fragment = ""
	connection, response, err := websocket.Dial(ctx, wsURL.String(), &websocket.DialOptions{
		HTTPClient:   client,
		HTTPHeader:   http.Header{"Origin": []string{origin}},
		Subprotocols: []string{"chirypto.v1", "chirypto-ticket." + ticket},
	})
	if err != nil {
		if response != nil {
			return fmt.Errorf("authenticated WSS upgrade was rejected with HTTP %d", response.StatusCode)
		}
		return errors.New("authenticated WSS connection could not be established")
	}
	if connection.Subprotocol() != "chirypto.v1" {
		_ = connection.Close(websocket.StatusPolicyViolation, "unexpected subprotocol")
		return errors.New("authenticated WSS negotiated an unexpected subprotocol")
	}
	if err := connection.Close(websocket.StatusNormalClosure, "Phase 17 smoke check"); err != nil {
		return errors.New("authenticated WSS connection could not close cleanly")
	}
	return nil
}

func parseLocalBaseURL(raw string) (*url.URL, error) {
	base, err := url.Parse(raw)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Path != "" && base.Path != "/") {
		return nil, errors.New("base URL must be a local HTTPS origin")
	}
	host := strings.ToLower(base.Hostname())
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("WSS smoke check is restricted to loopback ingress")
	}
	base.Path = ""
	return base, nil
}

func loginOrRegister(ctx context.Context, client *http.Client, base *url.URL, origin, password string) (string, error) {
	credentials := map[string]string{"email": smokeEmail, "password": password}
	status, body, err := postJSON(ctx, client, base, origin, "POST", "/api/v1/auth/browser/login", "", credentials)
	if err != nil {
		return "", err
	}
	if status == http.StatusOK {
		return parseAccessToken(body)
	}
	if status != http.StatusUnauthorized {
		return "", fmt.Errorf("browser login returned HTTP %d", status)
	}
	status, body, err = postJSON(ctx, client, base, origin, "POST", "/api/v1/auth/browser/register", "", credentials)
	if err != nil {
		return "", err
	}
	if status == http.StatusCreated {
		return parseAccessToken(body)
	}
	if status != http.StatusConflict {
		return "", fmt.Errorf("browser registration returned HTTP %d", status)
	}
	status, body, err = postJSON(ctx, client, base, origin, "POST", "/api/v1/auth/browser/login", "", credentials)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("browser login after account conflict returned HTTP %d", status)
	}
	return parseAccessToken(body)
}

func parseAccessToken(body []byte) (string, error) {
	var session browserSession
	if err := json.Unmarshal(body, &session); err != nil || session.AccessToken == "" {
		return "", errors.New("browser authentication response did not contain an access token")
	}
	return session.AccessToken, nil
}

func issueTicket(ctx context.Context, client *http.Client, base *url.URL, origin, accessToken string) (string, error) {
	status, body, err := postJSON(ctx, client, base, origin, "POST", "/api/v1/me/realtime/ticket", accessToken, nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("browser realtime ticket endpoint returned HTTP %d", status)
	}
	var ticket browserTicket
	if err := json.Unmarshal(body, &ticket); err != nil || ticket.Ticket == "" {
		return "", errors.New("browser realtime ticket response was invalid")
	}
	return ticket.Ticket, nil
}

func revokeSmokeSession(ctx context.Context, client *http.Client, base *url.URL, accessToken string) error {
	status, _, err := postJSON(ctx, client, base, "", "POST", "/api/v1/auth/logout", accessToken, nil)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return fmt.Errorf("logout returned HTTP %d", status)
	}
	return nil
}

func postJSON(ctx context.Context, client *http.Client, base *url.URL, origin, method, path, accessToken string, payload any) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, errors.New("could not prepare local smoke request")
		}
		body = strings.NewReader(string(encoded))
	}
	endpoint := *base
	endpoint.Path = path
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return 0, nil, errors.New("could not prepare local smoke request")
	}
	request.Header.Set("Origin", origin)
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if accessToken != "" {
		request.Header.Set("Authorization", "Bearer "+accessToken)
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, errors.New("local API request failed")
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(responseBody) > maxResponseBytes {
		return 0, nil, errors.New("local API response was unreadable or oversized")
	}
	return response.StatusCode, responseBody, nil
}
