package harnessprovider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func fakeChatCLI(name, prompt string) {
	args := strings.Join(os.Args[1:], " ")
	if strings.Contains(args, "private") || !strings.HasPrefix(prompt, "Reply with text only.") || !strings.Contains(prompt, "private instructions\n\n") {
		os.Exit(9)
	}
	if name == Codex {
		for _, required := range []string{"exec --sandbox read-only", "--ignore-user-config", "--ephemeral", "--disable shell_tool", "--disable plugins", "--json"} {
			if !strings.Contains(args, required) {
				os.Exit(10)
			}
		}
		fmt.Println(`{"type":"thread.started","thread_id":"private"}`)
		fmt.Println(`{"type":"item.completed","item":{"type":"reasoning","text":"private"}}`)
		fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"Olá"}}`)
		if strings.HasSuffix(prompt, "abort") {
			time.Sleep(15 * time.Second)
		}
		fmt.Println(`{"type":"turn.completed"}`)
		return
	}
	for _, required := range []string{"--safe-mode", "--restricted", "--tools  --", "--strict-mcp-config", "--no-session-persistence", "--output-format stream-json", "--include-partial-messages", "--verbose", "--model haiku"} {
		if !strings.Contains(args, required) {
			os.Exit(11)
		}
	}
	fmt.Println(`{"type":"system","session_id":"private"}`)
	fmt.Println(`{"type":"stream_event","event":{"delta":{"type":"thinking_delta","text":"private"}}}`)
	fmt.Println(`{"type":"stream_event","parent_tool_use_id":"private","event":{"delta":{"type":"text_delta","text":"private"}}}`)
	fmt.Println(`{"type":"stream_event","event":{"delta":{"type":"text_delta","text":"Ol"}}}`)
	if strings.HasSuffix(prompt, "abort") {
		time.Sleep(15 * time.Second)
	}
	fmt.Println(`{"type":"stream_event","event":{"delta":{"type":"text_delta","text":"á"}}}`)
	fmt.Println(`{"type":"result","subtype":"success","result":"Olá"}`)
}

func TestLocalChatUsesRestrictedCLI(t *testing.T) {
	for _, key := range []string{"AKOFLOW_API_TOKEN", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "NODE_OPTIONS"} {
		t.Setenv(key, "private")
	}
	for _, tc := range []struct {
		provider, model string
		want            []string
	}{
		{Codex, "default", []string{"Olá"}},
		{Claude, "haiku", []string{"Ol", "á"}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			file := installCLI(t, tc.provider)
			_, stream, _, err := New(store{}).BindConversation(t.Context(), tc.provider, tc.model)
			require.NoError(t, err)
			var chunks []string
			emit := func(s string) error {
				chunks = append(chunks, s)
				return nil
			}
			require.NoError(t, stream(t.Context(), "private instructions", "private prompt", emit))
			require.Equal(t, tc.want, chunks)
			chunks = nil
			for _, prompt := range []string{"fail", "huge", "empty"} {
				err := stream(t.Context(), "private instructions", prompt, emit)
				require.Error(t, err)
				require.NotContains(t, err.Error(), "private")
				require.Empty(t, chunks)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			stop := errors.New("client stopped reading")
			err = stream(ctx, "private instructions", "abort", func(string) error { return stop })
			require.ErrorIs(t, err, stop)
			require.NoError(t, ctx.Err(), "callback must reach the consumer before the process exits")
			require.NoError(t, os.Remove(file))
			require.ErrorIs(t, stream(ctx, "", "", emit), ErrConnectionChanged)
		})
	}
}

func TestCLIRejectsFailedAndIncompleteStreams(t *testing.T) {
	for _, test := range []struct{ id, events string }{
		{Codex, `{"type":"turn.failed","error":"private"}`},
		{Codex, `{"type":"item.completed","item":{"type":"agent_message","text":"partial"}}`},
		{Claude, `{"type":"result","is_error":true,"subtype":"error","result":"private"}`},
		{Claude, `{"type":"stream_event","event":{"delta":{"type":"input_json_delta","text":"private"}}}`},
	} {
		cli := localAgent{id: test.id}
		out := textStream{check: func() error { return nil }, emit: func(text string) error {
			require.NotContains(t, text, "private")
			return nil
		}}
		err := cli.events(t.Context(), strings.NewReader(test.events), &out)
		require.ErrorIs(t, err, errStream)
	}
}
