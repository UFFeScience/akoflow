package harnessprovider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

var errStream = errors.New("model returned an invalid or incomplete chat stream")

// Only assistant text crosses the provider boundary. Hold a possible prefix
// of a reflected API key until the next chunk disambiguates it.
type textStream struct {
	emit         func(string) error
	check        func() error
	key, pending string
	bytes        int
	hasText      bool
}

func (out *textStream) write(text string) error {
	if out.emit == nil {
		return errors.New("a chat stream consumer is required")
	}
	if text == "" {
		return nil
	}
	out.bytes += len(text)
	if out.bytes > 1<<20 {
		return errors.New("chat answer exceeded the output limit")
	}
	out.hasText = out.hasText || strings.TrimSpace(text) != ""
	if out.key != "" {
		text = out.pending + text
		if strings.Contains(text, out.key) {
			return errStream
		}
		out.pending = ""
		for size := min(len(text), len(out.key)-1); size > 0; size-- {
			cut := len(text) - size
			if strings.HasPrefix(out.key, text[cut:]) {
				out.pending = text[cut:]
				text = text[:cut]
				break
			}
		}
	}
	if text == "" {
		return nil
	}
	if err := out.check(); err != nil {
		return err
	}
	return out.emit(text)
}

func (out *textStream) finish() error {
	if err := out.check(); err != nil {
		return err
	}
	if !out.hasText {
		return errStream
	}
	if out.pending != "" {
		return out.emit(out.pending)
	}
	return nil
}

func streamLines(reader io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(io.LimitReader(reader, 8<<20))
	scanner.Buffer(nil, 1<<20)
	return scanner
}

func (c *Client) stream(ctx context.Context, conn connection, model, system, prompt string, out *textStream) error {
	path, body, err := conn.chatRequest(model, system, prompt, true)
	if err != nil {
		return err
	}
	reader, err := c.open(ctx, conn, path, body, "text/event-stream")
	if err != nil {
		return err
	}
	defer reader.Close()
	lines := streamLines(reader)
	for lines.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, ok := strings.CutPrefix(lines.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			return out.finish()
		}
		if err := out.completion([]byte(data)); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errStream
}

func (out *textStream) completion(data []byte) error {
	var event struct {
		Error   *json.RawMessage `json:"error"`
		Choices []struct {
			Delta  message `json:"delta"`
			Finish string  `json:"finish_reason"`
		} `json:"choices"`
	}
	if json.Unmarshal(data, &event) != nil || event.Error != nil {
		return errStream
	}
	if len(event.Choices) == 0 {
		return nil
	}
	choice := event.Choices[0]
	if choice.Finish != "" && choice.Finish != "stop" {
		return errors.New("model stopped before completing its answer")
	}
	return out.write(choice.Delta.Content)
}
