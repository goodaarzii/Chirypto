package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const recoveryPayload = "chirypto-nats-recovery-check-v1"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 4 {
		return fmt.Errorf("usage: nats-recovery-check <publish|verify> <url> <stream> <subject>")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	connection, err := nats.Connect(args[1], nats.Name("chirypto-nats-recovery-check"), nats.Timeout(3*time.Second))
	if err != nil {
		return fmt.Errorf("connect to isolated NATS test server: %w", err)
	}
	defer connection.Close()

	js, err := jetstream.New(connection)
	if err != nil {
		return fmt.Errorf("initialize JetStream client: %w", err)
	}

	switch args[0] {
	case "publish":
		stream, err := js.CreateStream(ctx, jetstream.StreamConfig{
			Name:      args[2],
			Subjects:  []string{args[3]},
			Retention: jetstream.LimitsPolicy,
			MaxMsgs:   1,
			MaxAge:    10 * time.Minute,
			Storage:   jetstream.FileStorage,
			Replicas:  1,
		})
		if err != nil {
			return fmt.Errorf("create isolated file-backed stream: %w", err)
		}

		legacyJS, err := connection.JetStream()
		if err != nil {
			return fmt.Errorf("initialize JetStream publisher: %w", err)
		}
		ack, err := legacyJS.PublishMsg(
			&nats.Msg{Subject: args[3], Data: []byte(recoveryPayload)},
			nats.Context(ctx),
			nats.MsgId("chirypto-nats-recovery-check-v1"),
		)
		if err != nil {
			return fmt.Errorf("publish synthetic recovery message: %w", err)
		}
		if ack.Sequence != 1 {
			return fmt.Errorf("unexpected initial stream sequence %d", ack.Sequence)
		}

		info, err := stream.Info(ctx)
		if err != nil {
			return fmt.Errorf("inspect isolated stream after publish: %w", err)
		}
		if info.State.Msgs != 1 {
			return fmt.Errorf("expected one stored message, got %d", info.State.Msgs)
		}
		fmt.Println("Published and confirmed one synthetic message in a file-backed stream.")
		return nil
	case "verify":
		stream, err := js.Stream(ctx, args[2])
		if err != nil {
			return fmt.Errorf("reopen recovered JetStream stream: %w", err)
		}
		info, err := stream.Info(ctx)
		if err != nil {
			return fmt.Errorf("inspect recovered stream: %w", err)
		}
		if info.State.Msgs != 1 {
			return fmt.Errorf("expected one recovered message, got %d", info.State.Msgs)
		}
		message, err := stream.GetMsg(ctx, 1)
		if err != nil {
			return fmt.Errorf("read recovered message: %w", err)
		}
		if message.Subject != args[3] || string(message.Data) != recoveryPayload {
			return fmt.Errorf("recovered message did not match the test subject and payload")
		}
		fmt.Println("Recovered the stream and verified its stored message and sequence.")
		return nil
	default:
		return fmt.Errorf("unsupported action %q", args[0])
	}
}
