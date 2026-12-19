package command

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	workflow "github.com/UFFeScience/akoflow/internal/cli/api/server_connector/server_connector_workflow"
	"github.com/UFFeScience/akoflow/internal/cli/validation"
)

func Release(args []string) error {
	flags := flag.NewFlagSet("release", flag.ContinueOnError)
	host := flags.String("host", "localhost", "daemon host")
	port := flags.String("port", "8080", "daemon port")
	run := flags.String("run", "", "execution run ID")
	payload := flags.String("payload", "", "JSON object required by a typed webhook")
	activity := flags.String("activity", "", "planned activity ID")
	if err := flags.Parse(args); err != nil {
		return err
	}
	validator := validation.New()
	if flags.NArg() != 0 || !validator.ValidateHost(*host) || strings.ContainsAny(*host, "/?#@") || !validator.ValidatePort(*port) || *run == "" || *activity == "" {
		return fmt.Errorf("usage: akoflow release -run ID -activity ID [-payload JSON] [-host HOST] [-port PORT]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return workflow.New().ReleaseGate(ctx, *host, *port, *run, *activity, *payload)
}
