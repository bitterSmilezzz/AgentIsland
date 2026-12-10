package remote

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/render"
	"agentisland.local/core/settings"
)

const smtpFixtureHost = "smtp.fixture.test"

// TestProductionSMTPTransportKeepsTheAnchoredSettings pins the three settings that
// only exist in the production constructor. A fixture that supplies its own trust
// roots or its own budget can be fully green while the shipped path trusts anything
// or waits forever, so the shipped values are asserted directly instead.
func TestSMTPProductionTransportKeepsTheAnchoredSettings(t *testing.T) {
	// The baseline is asserted separately so a change to either side is caught:
	// comparing the constructor only against deliveryTimeout would follow it.
	if deliveryTimeout != 10*time.Second {
		t.Errorf("deliveryTimeout is %v, the documented budget is 10s", deliveryTimeout)
	}
	transport := productionSMTPTransport()
	if transport.roots != nil {
		t.Errorf("production SMTP supplied its own roots; the system trust store is nil: %v", transport.roots)
	}
	if transport.timeout != deliveryTimeout {
		t.Errorf("production SMTP budget is %v, expected deliveryTimeout %v", transport.timeout, deliveryTimeout)
	}
	if transport.dialTCP == nil {
		t.Error("production SMTP has no dialer")
	}
}

// TestSMTPTransportDeclaresVersionAndVerification pins the handshake settings the
// fixture cannot observe. A server that only offers TLS 1.0/1.1 is refused by the
// client's own minimum, so the declaration is asserted on the returned config as
// well as end to end.
func TestSMTPTransportDeclaresVersionAndVerification(t *testing.T) {
	transport := productionSMTPTransport()
	config := transport.tlsConfig(smtpFixtureHost)
	if config.MinVersion != tls.VersionTLS12 {
		t.Errorf("SMTP minimum version is %#x, expected TLS 1.2", config.MinVersion)
	}
	if config.ServerName != smtpFixtureHost {
		t.Errorf("SMTP server name is %q, expected the configured host", config.ServerName)
	}
	if config.InsecureSkipVerify || config.RootCAs != transport.roots {
		t.Errorf("SMTP verification drifted from the system trust store: %+v", config)
	}
}

func TestSMTPRefusesAServerThatOnlyOffersObsoleteVersions(t *testing.T) {
	transport, request, serverResult := startSMTPFixtureWith(t, func(connection *tls.Conn) error {
		if err := connection.Handshake(); err == nil {
			return errors.New("SMTP server completed TLS without offering a modern version")
		}
		return nil
	}, func(config *tls.Config) { config.MinVersion, config.MaxVersion = tls.VersionTLS10, tls.VersionTLS11 })
	if result := transport.send(request, time.Now()); result.accepted || result.text != "SMTP 连接失败" {
		t.Errorf("obsolete-only TLS server was not refused at the connection stage: %+v", result)
	}
	if err := <-serverResult; err != nil {
		t.Fatal(err)
	}
}

func TestSMTPImplicitTLS(t *testing.T) {
	transport, request, serverResult := startSMTPFixture(t, func(connection *tls.Conn) error {
		return serveSMTPFixture(connection, false)
	})
	if result := transport.send(request, time.Now()); !result.accepted {
		t.Errorf("implicit TLS SMTP delivery was not accepted: %+v", result)
	}
	if err := <-serverResult; err != nil {
		t.Fatal(err)
	}
}

func TestSMTPRejectsWrongCertificateName(t *testing.T) {
	transport, request, serverResult := startSMTPFixture(t, func(connection *tls.Conn) error {
		if err := connection.Handshake(); err == nil {
			return errors.New("SMTP server completed TLS with a certificate for the wrong name")
		}
		return nil
	})
	request.SMTP.Host = "other.fixture.test"
	if result := transport.send(request, time.Now()); result.accepted || result.text != "SMTP 连接失败" {
		t.Errorf("wrong certificate name was not rejected before SMTP: %+v", result)
	}
	if err := <-serverResult; err != nil {
		t.Fatal(err)
	}
}

func TestSMTPReturnsRetryableFailureWhenServerStopsResponding(t *testing.T) {
	transport, request, serverResult := startSMTPFixture(t, func(connection *tls.Conn) error {
		return serveSMTPFixture(connection, true)
	})
	transport.timeout = time.Second
	started := time.Now()
	result := transport.send(request, started)
	elapsed := time.Since(started)
	if elapsed < transport.timeout {
		t.Errorf("SMTP stopped before its deadline: %v", elapsed)
	}
	// The fixture's own watchdog is 4s. Staying under it proves the client gave up
	// on its own deadline, not because the server closed the connection.
	if elapsed > 2*time.Second {
		t.Errorf("SMTP waited %v: the client deadline did not fire, the fixture watchdog did", elapsed)
	}
	if result.accepted || result.permanent || result.bounced || result.text != "SMTP 收件人失败" {
		t.Errorf("silent server did not yield a retryable recipient-stage failure: %+v", result)
	}
	if err := <-serverResult; err != nil {
		t.Fatal(err)
	}
}

func TestSMTPRejectionKeepsRecipientAndContentVerdictsDistinct(t *testing.T) {
	cases := []struct {
		name   string
		atData bool
		want   DeliveryState
	}{
		{name: "recipient 550", want: DeliveryBounced},
		{name: "content 554", atData: true, want: DeliveryUnknown},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			transport, _, serverResult := startSMTPFixture(t, func(connection *tls.Conn) error {
				reader, err := smtpFixtureAtRecipient(connection)
				if err != nil {
					return err
				}
				reply := "550 recipient refused\r\n"
				if test.atData {
					if _, err := io.WriteString(connection, "250 recipient accepted\r\n"); err != nil {
						return err
					}
					if line, err := reader.ReadLine(); err != nil || line != "DATA" {
						return fmt.Errorf("SMTP fixture expected DATA: %v", err)
					}
					reply = "554 content refused\r\n"
				}
				_, err = io.WriteString(connection, reply)
				return err
			})
			n := newTestNotifier(func(request render.Request) outcome {
				return transport.send(request, time.Now())
			}, func(Channel) (string, bool) { return "fixture-value", true })
			config := settings.ChannelConfig{
				SMTPHost: smtpFixtureHost, SMTPPort: 465,
				SMTPUser: "sender@example.test", SMTPTo: "recipient@example.test",
			}
			result := n.DispatchResult(testInputs(), testPolicy(), SmtpEmail, config, Presence{})
			if err := <-serverResult; err != nil {
				t.Fatal(err)
			}
			if result.Kind != ResultFailed || result.Tries != 1 {
				t.Fatalf("an SMTP 5xx must fail once: %+v", result)
			}
			history := n.Recent()
			if len(history) != 1 || history[0].Delivery != test.want || history[0].Accepted || history[0].DeliveryLabel != test.want.Label() {
				t.Fatalf("delivery history did not preserve %s: %+v", test.want, history)
			}
		})
	}
}

func TestSMTPRetryRequiresAnExplicitRefusalAfterData(t *testing.T) {
	for _, test := range []struct {
		name         string
		firstReply   string
		wantTries    int
		wantDelivery DeliveryState
	}{
		{name: "lost final reply", wantTries: 1, wantDelivery: DeliveryUnconfirmed},
		{name: "explicit temporary refusal", firstReply: "451 temporarily refused\r\n", wantTries: 2, wantDelivery: DeliveryAccepted},
	} {
		t.Run(test.name, func(t *testing.T) {
			bodies := 0
			n := newTestNotifier(func(request render.Request) outcome {
				receivedBody := false
				reply := test.firstReply
				if bodies != 0 {
					reply = "250 message accepted\r\n"
				}
				transport, _, serverResult := startSMTPFixture(t, func(connection *tls.Conn) error {
					reader, err := smtpFixtureAtRecipient(connection)
					if err != nil {
						return err
					}
					if _, err := io.WriteString(connection, "250 recipient accepted\r\n"); err != nil {
						return err
					}
					if line, err := reader.ReadLine(); err != nil || line != "DATA" {
						return fmt.Errorf("SMTP fixture expected DATA: %v", err)
					}
					if _, err := io.WriteString(connection, "354 send the body\r\n"); err != nil {
						return err
					}
					if _, err := reader.ReadDotBytes(); err != nil {
						return fmt.Errorf("SMTP fixture expected a complete body: %w", err)
					}
					receivedBody = true
					if reply == "" {
						return nil // Drop the connection after receiving the body.
					}
					_, err = io.WriteString(connection, reply)
					return err
				})
				out := transport.send(request, time.Now())
				if err := <-serverResult; err != nil {
					t.Fatal(err)
				}
				if receivedBody {
					bodies++
				}
				return out
			}, func(Channel) (string, bool) { return "fixture-value", true })
			config := settings.ChannelConfig{
				SMTPHost: smtpFixtureHost, SMTPPort: 465,
				SMTPUser: "sender@example.test", SMTPTo: "recipient@example.test",
			}
			result := n.DispatchResult(testInputs(), testPolicy(), SmtpEmail, config, Presence{})
			if result.Tries != test.wantTries || bodies != test.wantTries {
				t.Fatalf("SMTP server received %d complete messages across %d attempts, want %d", bodies, result.Tries, test.wantTries)
			}
			history := n.Recent()
			if len(history) != 1 || history[0].Delivery != test.wantDelivery || history[0].Accepted != (test.wantDelivery == DeliveryAccepted) {
				t.Fatalf("SMTP history did not preserve %s: %+v", test.wantDelivery, history)
			}
			if test.wantDelivery == DeliveryUnconfirmed && (result.Kind != ResultUnconfirmed || !strings.HasPrefix(result.Text, "未确认受理")) {
				t.Fatalf("lost acknowledgement must stay unconfirmed: %q", result.Text)
			}
		})
	}
}

func startSMTPFixture(t *testing.T, serve func(*tls.Conn) error) (smtpTransport, render.Request, <-chan error) {
	t.Helper()
	return startSMTPFixtureWith(t, serve, nil)
}

// startSMTPFixtureWith lets a test shape the fixture's own TLS config. It is the
// server side that varies; the client always uses the production declaration.
func startSMTPFixtureWith(t *testing.T, serve func(*tls.Conn) error, shape func(*tls.Config)) (smtpTransport, render.Request, <-chan error) {
	t.Helper()
	certificate, roots := smtpFixtureCertificate(t)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	if err := listener.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		socket, err := listener.Accept()
		if err != nil {
			finished <- err
			return
		}
		defer socket.Close()
		// The fixture has its own, longer watchdog so a broken client cannot hang
		// the suite. A timeout on this side is distinct from a client-side close.
		if err := socket.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
			finished <- err
			return
		}
		serverConfig := &tls.Config{
			Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12,
		}
		if shape != nil {
			shape(serverConfig)
		}
		connection := tls.Server(socket, serverConfig)
		finished <- serve(connection)
	}()
	request := render.Request{
		SMTP: &render.SmtpTarget{
			Host: smtpFixtureHost, Port: 465, User: "fixture-user", Password: "fixture-value",
			From: "sender@example.test", To: "recipient@example.test",
		},
		Body: "Synthetic SMTP body",
	}
	transport := smtpTransport{
		timeout: 2 * time.Second,
		roots:   roots,
		dialTCP: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != net.JoinHostPort(request.SMTP.Host, "465") {
				t.Errorf("SMTP selected %s %q instead of TCP port 465 for its configured host", network, address)
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
		},
	}
	return transport, request, finished
}

func smtpFixtureAtRecipient(connection *tls.Conn) (*textproto.Reader, error) {
	if err := connection.Handshake(); err != nil {
		return nil, fmt.Errorf("SMTP fixture TLS handshake: %w", err)
	}
	if connection.ConnectionState().ServerName != smtpFixtureHost {
		return nil, errors.New("SMTP client did not send the configured server name in TLS")
	}
	reader := textproto.NewReader(bufio.NewReader(connection))
	for _, step := range []struct{ reply, command string }{
		{"220 fixture ready", "EHLO "},
		{"250-fixture\r\n250 AUTH PLAIN", "AUTH PLAIN "},
		{"235 authenticated", "MAIL FROM:<sender@example.test>"},
		{"250 sender accepted", "RCPT TO:<recipient@example.test>"},
	} {
		if _, err := io.WriteString(connection, step.reply+"\r\n"); err != nil {
			return nil, err
		}
		line, err := reader.ReadLine()
		if err != nil || !strings.HasPrefix(line, step.command) {
			// Log the expected command only. An unexpected line may contain AUTH data.
			return nil, fmt.Errorf("SMTP fixture expected %q: %v", step.command, err)
		}
	}
	return reader, nil
}

func serveSMTPFixture(connection *tls.Conn, silentAfterRecipient bool) error {
	reader, err := smtpFixtureAtRecipient(connection)
	if err != nil {
		return err
	}
	if silentAfterRecipient {
		if _, err := reader.ReadLine(); !errors.Is(err, io.EOF) {
			return fmt.Errorf("silent SMTP fixture did not observe a client close before its watchdog: %v", err)
		}
		return nil
	}
	if _, err := io.WriteString(connection, "250 recipient accepted\r\n"); err != nil {
		return err
	}
	if line, err := reader.ReadLine(); err != nil || line != "DATA" {
		return fmt.Errorf("SMTP fixture did not receive DATA: %v", err)
	}
	if _, err := io.WriteString(connection, "354 send the body\r\n"); err != nil {
		return err
	}
	message, err := reader.ReadDotBytes()
	if err != nil || !strings.HasSuffix(string(message), "\nSynthetic SMTP body\n") {
		return fmt.Errorf("SMTP fixture did not receive the expected message: %v", err)
	}
	if _, err := io.WriteString(connection, "250 message accepted\r\n"); err != nil {
		return err
	}
	if line, err := reader.ReadLine(); err != nil || line != "QUIT" {
		return fmt.Errorf("SMTP fixture did not receive QUIT: %v", err)
	}
	_, err = io.WriteString(connection, "221 closing connection\r\n")
	return err
}

func smtpFixtureCertificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{smtpFixtureHost},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:        true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(parsed)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, roots
}
