package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/n1ckerr0r/avito-labs/internal/http/middleware"
)

type captureLogger struct {
	contexts []context.Context
	messages []string
	args     [][]any
}

func (l *captureLogger) InfoContext(context.Context, string, ...any) {
}

func (l *captureLogger) ErrorContext(ctx context.Context, msg string, args ...any) {
	l.contexts = append(l.contexts, ctx)
	l.messages = append(l.messages, msg)
	l.args = append(l.args, args)
}

func TestRecoverCorrelatesHandlerPanic(t *testing.T) {
	tp := sdktrace.NewTracerProvider()

	t.Cleanup(func() { assert.NoError(t, tp.Shutdown(context.Background())) })

	log := &captureLogger{}

	var handlerSpan trace.SpanContext

	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		handlerSpan = trace.SpanContextFromContext(r.Context())

		panic("test panic")
	})
	chain := middleware.Recover(log)(otelhttp.NewMiddleware("test", otelhttp.WithTracerProvider(tp))(middleware.Logging(log)(middleware.Recover(log)(handler))))
	rec := httptest.NewRecorder()
	chain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.NotEmpty(t, log.messages)
	assert.Equal(t, "panic recovered", log.messages[0])
	require.True(t, handlerSpan.IsValid())

	got := trace.SpanContextFromContext(log.contexts[0])
	assert.Equal(t, handlerSpan.TraceID(), got.TraceID())
	assert.Equal(t, handlerSpan.SpanID(), got.SpanID())
	assert.Contains(t, rec.Body.String(), "internal_error")
	require.Len(t, log.messages, 2)
	assert.Equal(t, "request handled", log.messages[1])
	assert.Contains(t, log.args[1], http.StatusInternalServerError)
}

func TestOuterRecoverCatchesTracingPanic(t *testing.T) {
	log := &captureLogger{}
	failingMiddleware := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("middleware panic") })
	rec := httptest.NewRecorder()
	middleware.Recover(log)(failingMiddleware).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, []string{"panic recovered"}, log.messages)
	assert.Contains(t, rec.Body.String(), "internal_error")
}
