package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/api/handlers/workflow_engine_api_handler"
	appbuild "github.com/UFFeScience/akoflow/internal/application/build"
	applicationcloud "github.com/UFFeScience/akoflow/internal/application/cloudcatalog"
	cloudprovision "github.com/UFFeScience/akoflow/internal/application/cloudprovision"
	applicationexecution "github.com/UFFeScience/akoflow/internal/application/execution"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/application/harnessprovider"
	"github.com/UFFeScience/akoflow/internal/application/ports"
	appstorage "github.com/UFFeScience/akoflow/internal/application/storage"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/hubpublish"
	"github.com/UFFeScience/akoflow/internal/infrastructure/config"
	cloudcredential "github.com/UFFeScience/akoflow/internal/infrastructure/credentials/cloud"
	"github.com/UFFeScience/akoflow/internal/infrastructure/credentials/sshkey"
	"github.com/UFFeScience/akoflow/internal/infrastructure/credentials/token"
	"github.com/UFFeScience/akoflow/internal/infrastructure/database"
	dbharness "github.com/UFFeScience/akoflow/internal/infrastructure/database/harness"
	databaseprovenance "github.com/UFFeScience/akoflow/internal/infrastructure/database/provenance"
	databasesearch "github.com/UFFeScience/akoflow/internal/infrastructure/database/search"
	"github.com/UFFeScience/akoflow/internal/infrastructure/instancearchive"
	planningplugin "github.com/UFFeScience/akoflow/internal/infrastructure/plugins/planning"
	infratransfer "github.com/UFFeScience/akoflow/internal/infrastructure/transfer"
	"github.com/UFFeScience/akoflow/internal/mcpcontrol"
	"github.com/UFFeScience/akoflow/internal/provider"
	ansiblecloud "github.com/UFFeScience/akoflow/internal/provider/cloud/ansible"
	gcpcloud "github.com/UFFeScience/akoflow/internal/provider/cloud/gcp"
	terraformcloud "github.com/UFFeScience/akoflow/internal/provider/cloud/terraform"
	"github.com/UFFeScience/akoflow/internal/provider/kubernetes"
	"github.com/UFFeScience/akoflow/internal/provider/local"
	"github.com/UFFeScience/akoflow/internal/provider/slurm"
	filesystem "github.com/UFFeScience/akoflow/internal/provider/storage/filesystem"
	s3 "github.com/UFFeScience/akoflow/internal/provider/storage/s3"
	sshfilesystem "github.com/UFFeScience/akoflow/internal/provider/storage/sshfilesystem"
)

func buildCloudProvisioner(
	storage persistence,
	settings config.Settings,
	credentials *cloudcredential.Manager,
	sshKeys *sshkey.Manager,
) ports.CloudProvisioner {
	return cloudprovision.New(
		storage.cloud,
		storage.environments,
		credentials,
		sshKeys,
		terraformcloud.Runner{Root: settings.TerraformWorkspace, Binary: settings.TerraformBinary},
		ansiblecloud.Runner{Root: settings.TerraformWorkspace, Binary: settings.AnsiblePlaybookBinary},
	).WithHostTrustVerifier(gcpcloud.HostVerifier{Catalog: gcpcloud.New(nil), Root: filepath.Join("storage", "credentials", "ssh", "cloud-generations")})
}

func buildAPI(
	ctx context.Context,
	storage persistence,
	settings config.Settings,
	connections ports.ConnectionHealthMonitor,
	discovery ports.EnvironmentDiscovery,
	console ports.ConsoleCommands,
	terminal ports.InteractiveConsole,
	sshKeys *sshkey.Manager,
	cloudCredentials *cloudcredential.Manager,
	cloudProvisioner ports.CloudProvisioner,
	planning workflow_engine_api_handler.PlanningOrchestrator,
	activities *applicationexecution.Controller,
) (*workflow_engine_api_handler.Handler, error) {
	cloudCatalog := applicationcloud.New(storage.environments, cloudCredentials, storage.cloud, gcpcloud.New(nil))
	// Never expose the process filesystem as a storage browser. Local storage is
	// opt-in and must have a deliberately configured, bounded root.
	browsers := appstorage.Registry{domain.StorageSSH: sshfilesystem.New(storage.environments, provider.OSCommandExecutor{}), domain.StorageS3: s3.New(nil, nil), domain.StorageMinIO: s3.New(nil, nil)}
	if settings.LocalStorageRoot != "" {
		fs, err := filesystem.New(domain.StorageLocal, settings.LocalStorageRoot)
		if err != nil {
			return nil, err
		}
		browsers[domain.StorageLocal], browsers[domain.StoragePVC], browsers[domain.StorageNFS], browsers[domain.StorageLustre] = fs, fs, fs, fs
	}
	ssh := sshfilesystem.New(storage.environments, provider.OSCommandExecutor{}).WithCloudStore(storage.cloud)
	browsers[domain.StorageSSH] = ssh
	manager := appbuild.Manager{Root: settings.ArtifactStoreRoot, MaxBytes: settings.BuildContextMaxBytes, Catalog: storage.data}
	manager.Executor = appbuild.Executor{Catalog: storage.data, Contexts: manager, Runner: provider.OSCommandExecutor{}, Buildctl: settings.Buildctl, Apptainer: settings.Apptainer, ArtifactStoreRoot: settings.ArtifactStoreRoot}
	archives, err := instancearchive.New(
		storage.database,
		instancearchive.ResolveDatabasePath(),
		instancearchive.DefaultRoot(),
		settings.ArtifactStoreRoot,
		config.GetVersion(),
	)
	if err != nil {
		return nil, err
	}
	if !storage.readOnly {
		go archives.RunBackupScheduler(ctx, func(err error) { log.Printf("instance backup: %v", err) })
	}
	var restart func()
	if strings.EqualFold(strings.TrimSpace(os.Getenv("AKOFLOW_RESTART_ON_INSTANCE_SWITCH")), "true") {
		restart = func() {
			time.Sleep(300 * time.Millisecond)
			os.Exit(0)
		}
	}
	workspaceVerifier := infratransfer.ActivityWorkspaceManager{Resolver: infratransfer.EnvironmentEndpointResolver{
		Connections: storage.environments, Cloud: storage.cloud, Provisioner: cloudProvisioner,
	}}
	journal := dbharness.Journal{DB: storage.database}
	if !storage.readOnly {
		if err := journal.Interrupt(ctx); err != nil {
			return nil, err
		}
	}
	providerRoot := filepath.Join(filepath.Dir(instancearchive.ResolveDatabasePath()), "credentials", "harness")
	harnessProviders := harnessprovider.New(token.New(providerRoot))
	if !storage.readOnly {
		if err := harnessProviders.ApplyPendingReset(); err != nil {
			return nil, fmt.Errorf("apply Harness credential reset: %w", err)
		}
	}
	return workflow_engine_api_handler.New(workflow_engine_api_handler.Dependencies{
		Harnesses:           harness.New(ctx, journal),
		HarnessProviders:    harnessProviders,
		Environments:        storage.environments,
		Search:              databasesearch.New(storage.analytics),
		Workflows:           storage.workflows,
		Plans:               storage.plans,
		Events:              storage.events,
		Validator:           planningplugin.NewValidator(),
		Executions:          storage.executions,
		ExecutionCommands:   storage.executions,
		Queue:               storage.events,
		ActivityInterrupter: applicationexecution.Interrupter{Store: storage.executions, Stopper: activities},
		WorkspaceVerifier:   workspaceVerifier,
		Topologies:          storage.topologies,
		Scopes:              storage.topologies,
		Data:                storage.data,
		Resources:           storage.resources,
		Instance:            storage.instance,
		Connections:         connections,
		Discovery:           discovery,
		SSHKeys:             sshKeys,
		KubernetesTokens:    token.New(settings.KubernetesTokenDirectory),
		Audit:               storage.audit,
		Console:             console,
		Terminal:            terminal,
		Storage:             appstorage.NewBrowserCoordinator(appstorage.CloudWorkspaceCatalog{Catalog: storage.storage, Cloud: storage.cloud}, browsers),
		Build:               manager,
		Planning:            planning,
		PlanningStore:       storage.plans,
		Provenance:          databaseprovenance.New(storage.analytics),
		Cloud:               storage.cloud,
		CloudOperations:     storage.cloud,
		CloudCatalog:        cloudCatalog,
		CloudProvisioner:    cloudProvisioner,
		CloudCredentials:    cloudCredentials,
		InstanceArchive:     archives,
		InstanceBackups:     archives,
		ReadOnly:            storage.readOnly,
		Restart:             restart,
		FactoryReset: func(_ context.Context) error {
			if err := hubpublish.ScheduleReset(filepath.Join(filepath.Dir(instancearchive.ResolveDatabasePath()), "credentials", "hub")); err != nil {
				return fmt.Errorf("schedule Hub credential reset: %w", err)
			}
			if err := mcpcontrol.ScheduleReset(mcpcontrol.StateDirectory(settings.MCPStateDirectory, instancearchive.ResolveDatabasePath())); err != nil {
				return fmt.Errorf("schedule MCP credential reset: %w", err)
			}
			if err := harnessProviders.ScheduleReset(); err != nil {
				return fmt.Errorf("schedule Harness credential reset: %w", err)
			}
			if err := database.ScheduleFactoryReset(instancearchive.ResolveDatabasePath()); err != nil {
				return err
			}
			// SSH keys can be an operator-provided read-only volume. They are not
			// owned by the database and must never make a factory reset fail.
			if err := os.RemoveAll(settings.KubernetesTokenDirectory); err != nil {
				return fmt.Errorf("remove managed Kubernetes credentials: %w", err)
			}
			return nil
		},
		ConnectionTest: func(ctx context.Context, connection domain.EnvironmentConnection) ports.ConnectionHealth {
			switch connection.Type {
			case domain.ConnectionKubernetes:
				return kubernetes.NewConnectionProber(settings.DefaultNamespace).Probe(ctx, connection)
			case domain.ConnectionSSH, domain.ConnectionAgent:
				return slurm.NewConnectionProber(provider.OSCommandExecutor{}).Probe(ctx, connection)
			case domain.ConnectionLocal:
				return local.NewConnectionProber().Probe(ctx, connection)
			default:
				return ports.ConnectionHealth{Message: "unsupported connection type"}
			}
		},
	})
}
