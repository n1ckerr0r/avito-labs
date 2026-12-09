package kafka

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestTraceContextPropagatesThroughHeaders(t *testing.T) {
	old := otel.GetTextMapPropagator()

	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(old) })

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	ctx, parent := provider.Tracer("test").Start(context.Background(), "publish")
	r := &kgo.Record{}
	inject(ctx, r)
	require.NotEmpty(t, r.Headers)
	next := extract(context.Background(), r)
	_, child := provider.Tracer("test").Start(next, "consume", trace.WithSpanKind(trace.SpanKindConsumer))
	child.End()
	parent.End()

	spans := recorder.Ended()
	require.Len(t, spans, 2)
	require.Equal(t, spans[1].SpanContext().TraceID(), spans[0].SpanContext().TraceID())
	require.Equal(t, spans[1].SpanContext().SpanID(), spans[0].Parent().SpanID())
	require.True(t, spans[0].Parent().IsRemote())
}
