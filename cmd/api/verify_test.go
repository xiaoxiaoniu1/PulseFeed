package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xiaoxiaoniu1/PulseFeed/internal/ideas"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestIdeaRoutes(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	defer otel.SetTracerProvider(otel.GetTracerProvider())
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))

	disabled := ideas.New(nil, "", "", "")
	configured := ideas.New(nil, "https://example.invalid", "test", "")
	hash := ideas.ContentHash("edit", []int64{1})
	for _, tc := range []struct {
		handler    *ideas.Handler
		path, body string
		status     int
	}{
		{disabled, "/ideas", `{}`, 503},
		{disabled, "/ideas/verify", `{}`, 503},
		{configured, "/ideas", `{"topic":" "}`, 400},
		{configured, "/ideas", `{"topic":"test","source_ids":[1,1]}`, 422},
		{configured, "/ideas/verify", `{"body":"edit","source_ids":[1],"content_hash":"` + hash + `","consent":false}`, 400},
		{configured, "/ideas/verify", `{"body":"edit","source_ids":[1],"content_hash":"bad","consent":true}`, 400},
	} {
		mux := newRouter()
		route(mux, "POST", "/ideas", tc.handler.Suggest)
		route(mux, "POST", "/ideas/verify", tc.handler.Verify)
		spans.Reset()
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		want := "POST " + tc.path
		if req.Pattern != want || rec.Code != tc.status {
			t.Errorf("%s %s: got %q %d, want %q %d", tc.path, tc.body, req.Pattern, rec.Code, want, tc.status)
		}
		ended := spans.Ended()
		if len(ended) != 1 || ended[0].Name() != want {
			t.Fatalf("expected one span named %q, got %v", want, ended)
		}
		if got := rec.Header().Get("X-Trace-ID"); got != ended[0].SpanContext().TraceID().String() {
			t.Errorf("%s: X-Trace-ID %q does not match span", want, got)
		}
	}
}
