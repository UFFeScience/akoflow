package harnessprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

func (cli localAgent) stream(ctx context.Context, path, model, system, prompt string, out *textStream) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	input := "Reply with text only. Never call tools or access the filesystem.\n" + system + "\n\n" + prompt
	// Parse on the request goroutine so each delta synchronously reaches its
	// consumer. A canceled request or rejected delta must stop the subprocess.
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		defer writer.Close()
		done <- executeCLI(ctx, path, cli.outputArguments(model, true), input, writer)
	}()
	err := cli.events(ctx, reader, out)
	reader.Close()
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if err == errStream {
			err = cli.streamError()
		}
		cancel()
		<-done
		return err
	}
	execErr := <-done
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if execErr != nil {
		return cli.streamError()
	}
	return out.finish()
}

func (cli localAgent) streamError() error {
	return fmt.Errorf("%s could not stream a response. Check the installation, sign-in and account limits on the daemon machine", cli.name)
}

type cliText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type cliEvent struct {
	Type  string  `json:"type"`
	Item  cliText `json:"item"`
	Event struct {
		Delta cliText `json:"delta"`
	} `json:"event"`
	Parent  string `json:"parent_tool_use_id"`
	Result  string `json:"result"`
	Subtype string `json:"subtype"`
	IsError bool   `json:"is_error"`
}

func (cli localAgent) events(ctx context.Context, reader io.Reader, out *textStream) error {
	lines := streamLines(reader)
	complete := false
	for lines.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var event cliEvent
		if json.Unmarshal(lines.Bytes(), &event) != nil {
			return errStream
		}
		if complete || event.Parent != "" {
			continue
		}
		var text string
		if cli.id == Codex {
			switch event.Type {
			case "turn.failed":
				return errStream
			case "item.completed":
				if event.Item.Type == "agent_message" {
					text = event.Item.Text
				}
			case "turn.completed":
				complete = true
			}
		} else {
			switch event.Type {
			case "stream_event":
				if event.Event.Delta.Type == "text_delta" {
					text = event.Event.Delta.Text
				}
			case "result":
				if event.IsError || event.Subtype != "success" {
					return errStream
				}
				complete = true
				if !out.hasText {
					text = event.Result
				}
			}
		}
		if err := out.write(text); err != nil {
			return err
		}
	}
	if !complete || lines.Err() != nil {
		return errStream
	}
	return nil
}
