package inference

import "testing"

func TestExtractTimingNativeAndMalformed(t *testing.T) {
	got := ExtractTiming([]byte(`{"usage":{"prompt_tokens":4,"completion_tokens":6},"timings":{"prompt_ms":20,"predicted_ms":30,"prompt_per_second":200,"predicted_per_second":200}}`))
	if got.PromptTokens == nil || *got.PromptTokens != 4 || got.CompletionTokens == nil || *got.CompletionTokens != 6 {
		t.Fatalf("usage = %+v", got)
	}
	if got.GenerationTPS == nil || *got.GenerationTPS != 200 {
		t.Fatalf("timing = %+v", got)
	}
	if malformed := ExtractTiming([]byte(`{"usage":{"prompt_tokens":"nope"},"timings":{"predicted_ms":-1}}`)); malformed.PromptTokens != nil || malformed.GenerationMS != nil {
		t.Fatalf("malformed timing = %+v", malformed)
	}
}

func TestSSETimingDoesNotBufferResponse(t *testing.T) {
	var p SSEParser
	p.Feed([]byte("data: {\"usage\":{\"completion_tokens\":3}}\n\n"))
	if p.Timing().CompletionTokens == nil || *p.Timing().CompletionTokens != 3 {
		t.Fatalf("timing = %+v", p.Timing())
	}
}
