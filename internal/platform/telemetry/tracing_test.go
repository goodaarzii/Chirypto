package telemetry

import (
	"context"
	"net"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	collectortracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
)

func TestSetupCreatesServiceSpansAndTracePropagation(t *testing.T) {
	serviceResource, err := newResource(context.Background(), "api", "test")
	if err != nil {
		t.Fatalf("newResource: %v", err)
	}
	var hasServiceName bool
	var hasEnvironment bool
	for _, value := range serviceResource.Attributes() {
		if value.Key == attribute.Key("service.name") && value.Value.AsString() == "api" {
			hasServiceName = true
		}
		if value.Key == attribute.Key("deployment.environment.name") && value.Value.AsString() == "test" {
			hasEnvironment = true
		}
	}
	if !hasServiceName || !hasEnvironment {
		t.Fatalf("OpenTelemetry resource missing service identity: service=%t environment=%t", hasServiceName, hasEnvironment)
	}
	provider, err := Setup(context.Background(), "api", "test", "")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown provider: %v", err)
		}
	})

	member, err := baggage.NewMember("test", "sensitive-value")
	if err != nil {
		t.Fatalf("create baggage member: %v", err)
	}
	testBaggage, err := baggage.New(member)
	if err != nil {
		t.Fatalf("create baggage: %v", err)
	}
	ctx := baggage.ContextWithBaggage(context.Background(), testBaggage)
	ctx, span := otel.Tracer("test").Start(ctx, "request")
	defer span.End()
	propagator := otel.GetTextMapPropagator()
	carrier := propagation.MapCarrier{}
	propagator.Inject(ctx, carrier)
	if carrier.Get("traceparent") == "" {
		t.Fatal("trace context was not injected")
	}
	if got := TraceParent(ctx); got != carrier.Get("traceparent") {
		t.Fatalf("persisted traceparent = %q, want %q", got, carrier.Get("traceparent"))
	}
	if carrier.Get("baggage") != "" {
		t.Fatalf("outbound baggage was propagated: %q", carrier.Get("baggage"))
	}
	incoming := propagation.MapCarrier{"traceparent": carrier.Get("traceparent"), "baggage": "user=untrusted"}
	extracted := propagator.Extract(context.Background(), incoming)
	if !trace.SpanContextFromContext(extracted).IsValid() {
		t.Fatal("trace context was not extracted")
	}
	if !trace.SpanContextFromContext(ContextWithTraceParent(context.Background(), carrier.Get("traceparent"))).IsValid() {
		t.Fatal("stored trace context was not restored")
	}
	if trace.SpanContextFromContext(ContextWithTraceParent(context.Background(), "invalid-traceparent")).IsValid() {
		t.Fatal("malformed stored trace context was accepted")
	}
	if got := baggage.FromContext(extracted).Len(); got != 0 {
		t.Fatalf("inbound baggage members = %d, want 0", got)
	}
}

func TestSetupRequiresServiceIdentity(t *testing.T) {
	if _, err := Setup(context.Background(), "", "test", ""); err == nil {
		t.Fatal("Setup accepted an empty service name")
	}
}

func TestSetupExportsSpansToOTLPReceiverAndShutdownFlushes(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for OTLP receiver: %v", err)
	}
	server := grpc.NewServer()
	requests := make(chan *collectortracepb.ExportTraceServiceRequest, 1)
	receiver := &testTraceReceiver{requests: requests}
	collectortracepb.RegisterTraceServiceServer(server, receiver)
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(server.Stop)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	provider, err := Setup(ctx, "api", "test", listener.Addr().String())
	if err != nil {
		t.Fatalf("setup OTLP trace exporter: %v", err)
	}
	spanCtx, span := provider.Tracer("telemetry-test").Start(ctx, "exported-test-span")
	if !trace.SpanContextFromContext(spanCtx).IsValid() {
		t.Fatal("created span has no valid span context")
	}
	span.End()
	if err := provider.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown and flush OTLP trace exporter: %v", err)
	}

	select {
	case request := <-requests:
		if len(request.ResourceSpans) == 0 || len(request.ResourceSpans[0].ScopeSpans) == 0 || len(request.ResourceSpans[0].ScopeSpans[0].Spans) == 0 {
			t.Fatalf("OTLP export contained no spans: %+v", request)
		}
		if request.ResourceSpans[0].Resource == nil {
			t.Fatal("OTLP export omitted the resource")
		}
		var foundServiceName bool
		for _, attribute := range request.ResourceSpans[0].Resource.Attributes {
			if attribute.Key == "service.name" && attribute.Value.GetStringValue() == "api" {
				foundServiceName = true
			}
		}
		if !foundServiceName {
			t.Fatalf("OTLP export omitted service.name=api: %+v", request.ResourceSpans[0].Resource.Attributes)
		}
	case <-ctx.Done():
		t.Fatalf("OTLP receiver did not receive exported span: %v", ctx.Err())
	}
}

type testTraceReceiver struct {
	collectortracepb.UnimplementedTraceServiceServer
	requests chan<- *collectortracepb.ExportTraceServiceRequest
}

func (r *testTraceReceiver) Export(_ context.Context, request *collectortracepb.ExportTraceServiceRequest) (*collectortracepb.ExportTraceServiceResponse, error) {
	r.requests <- request
	return &collectortracepb.ExportTraceServiceResponse{}, nil
}
