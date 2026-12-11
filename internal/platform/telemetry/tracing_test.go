package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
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
	provider, err := Setup(context.Background(), "api", "test")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown provider: %v", err)
		}
	})

	ctx, span := otel.Tracer("test").Start(context.Background(), "request")
	defer span.End()
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	if carrier.Get("traceparent") == "" {
		t.Fatal("trace context was not injected")
	}
	extracted := otel.GetTextMapPropagator().Extract(context.Background(), carrier)
	if !trace.SpanContextFromContext(extracted).IsValid() {
		t.Fatal("trace context was not extracted")
	}
}

func TestSetupRequiresServiceIdentity(t *testing.T) {
	if _, err := Setup(context.Background(), "", "test"); err == nil {
		t.Fatal("Setup accepted an empty service name")
	}
}
