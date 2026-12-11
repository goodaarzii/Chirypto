package telemetry

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
)

func Setup(ctx context.Context, service, environment string) (*trace.TracerProvider, error) {
	serviceResource, err := newResource(ctx, service, environment)
	if err != nil {
		return nil, err
	}
	provider := trace.NewTracerProvider(trace.WithResource(serviceResource))
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	return provider, nil
}

func newResource(ctx context.Context, service, environment string) (*resource.Resource, error) {
	if service == "" || environment == "" {
		return nil, errors.New("service and environment are required for telemetry")
	}
	serviceResource, err := resource.New(ctx, resource.WithAttributes(
		attribute.String("service.name", service),
		attribute.String("deployment.environment.name", environment),
	))
	if err != nil {
		return nil, errors.New("could not create OpenTelemetry service resource")
	}
	return serviceResource, nil
}
