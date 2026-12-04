package channel

import (
	"context"
	"sync"
	"testing"
)

func TestImmutableFormattedPresentationIsLocalAndCannotDowngradeLiteral(t *testing.T) {
	ctx, presentation := WithResponsePresentation(context.Background())
	_, other := WithResponsePresentation(ctx)
	if presentation.ImmutableFormatted() || IsImmutableFormattedResponse(ctx) {
		t.Fatal("ordinary response acquired immutable formatting")
	}
	derived := context.WithoutCancel(ctx)
	MarkImmutableFormattedResponse(derived)
	if !presentation.ImmutableFormatted() || !IsImmutableFormattedResponse(ctx) || presentation.Verbatim() || other.ImmutableFormatted() {
		t.Fatal("formatting policy crossed requests or required literal text")
	}
	var workers sync.WaitGroup
	for i := 0; i < 10; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			MarkVerbatimResponse(ctx)
			MarkImmutableFormattedResponse(derived)
			_ = presentation.ImmutableFormatted()
		}()
	}
	workers.Wait()
	if !presentation.Verbatim() || presentation.ImmutableFormatted() || IsImmutableFormattedResponse(ctx) {
		t.Fatal("formatting downgraded a literal response")
	}
	MarkImmutableFormattedResponse(context.Background())
	if IsImmutableFormattedResponse(context.Background()) {
		t.Fatal("formatting created state without a channel carrier")
	}
}
