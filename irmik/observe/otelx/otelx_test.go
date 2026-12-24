package otelx_test

import (
	"context"
	"testing"

	"github.com/boracomet/go-irmik/irmik/observe/otelx"
)

// Setup used to fail with "conflicting Schema URL" as soon as the SDK's default
// resource moved to a newer semantic-conventions version than this package.
func TestSetup(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	shutdown, err := otelx.Setup(t.Context(), otelx.Options{Service: "test"})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	_, span := otelx.Tracer("test").Start(t.Context(), "op")
	span.End()
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}
