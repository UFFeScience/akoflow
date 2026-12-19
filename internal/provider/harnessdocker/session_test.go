package harnessdocker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWorkerArchive(t *testing.T) {
	buf, err := build(t.Context(), "amd64")
	require.NoError(t, err)
	tr := tar.NewReader(buf)
	h, err := tr.Next()
	require.NoError(t, err)
	require.Equal(t, "harness", h.Name)
	require.Equal(t, int64(0555), h.Mode)
	var header [4]byte
	_, err = io.ReadFull(tr, header[:])
	require.NoError(t, err)
	require.Equal(t, "\x7fELF", string(header[:]))
	_, err = tr.Next()
	require.ErrorIs(t, err, io.EOF)
}

type sink struct{ bytes.Buffer }

func (*sink) Close() error { return nil }

func TestStructuredDecisionParsing(t *testing.T) {
	for _, text := range []string{`{"command":"bash","done":true}`, `{}{}`, `{"actions":[{"template":"x","image":"other"}]}`, `not JSON`, `{"reason":"good","actions":[{"template":"x"}]}`} {
		s := Session{ctx: t.Context(), in: &sink{}, out: bufio.NewScanner(strings.NewReader(`{"system":"rules","prompt":{"goal":"fit"}}`))}
		s.complete = func(ctx context.Context, system, prompt string) (string, error) {
			require.Equal(t, "rules", system)
			require.JSONEq(t, `{"goal":"fit"}`, prompt)
			return "\x60\x60\x60json\n" + text + "\n\x60\x60\x60", nil
		}
		d, err := s.Decide(harness.State{})
		if strings.Contains(text, "good") {
			require.NoError(t, err)
			require.Equal(t, "x", d.Actions[0].Template)
		} else {
			require.ErrorIs(t, err, harness.ErrFormat)
		}
		_, err = s.Decide(harness.State{})
		require.ErrorContains(t, err, "stopped")
	}
}

func TestContainerRuntime(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") == "" {
		t.Skip("requires local Docker")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for _, model := range []Complete{nil, func(_ context.Context, system, prompt string) (string, error) {
		require.Contains(t, prompt, "sample")
		return `{"reason":"test","actions":[{"template":"sample"}],"done":true}`, nil
	}} {
		agent, err := Open(ctx, uuid.NewString(), model)
		require.NoError(t, err)
		d, err := agent.Decide(harness.State{Catalog: []harness.Template{{Name: "sample"}}, ActivitiesLeft: 2, MaxPerTemplate: 1})
		agent.Close()
		require.NoError(t, err)
		require.True(t, d.Done)
		require.Equal(t, "sample", d.Actions[0].Template)
	}
}
