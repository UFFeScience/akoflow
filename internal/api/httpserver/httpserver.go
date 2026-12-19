package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/api/handlers/workflow_engine_api_handler"
	"github.com/UFFeScience/akoflow/internal/application/installationhealth"
	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/infrastructure/config"
	"github.com/UFFeScience/akoflow/internal/infrastructure/config/http_config"
	"github.com/UFFeScience/akoflow/internal/infrastructure/database"
	"github.com/UFFeScience/akoflow/internal/infrastructure/instancearchive"
	"github.com/UFFeScience/akoflow/internal/infrastructure/requestaudit"
	"github.com/UFFeScience/akoflow/internal/mcpbridge"
)

func HealthCheck(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// Preflight reports the engine capabilities required before an environment can
// be connected. Commands run in the engine process context, never in the UI.
func Preflight(w http.ResponseWriter, r *http.Request) {
	checks := []installationhealth.Probe{
		{ID: "docker", Check: installationhealth.Docker},
		{ID: "dockerWorkspace", Check: installationhealth.DockerWorkspace},
		{ID: "buildkit", Check: func(ctx context.Context) installationhealth.Observation {
			return installationhealth.BuildKit(ctx, os.Getenv("AKOFLOW_BUILDCTL"))
		}},
	}
	report := installationhealth.New(checks, nil, 3*time.Second, time.Minute).Snapshot(r.Context(), true)
	payload := make(map[string]any, len(report.Components))
	for _, observation := range report.Components {
		id := observation.ID
		if id == "daemon" {
			id = "server"
		}
		payload[id] = map[string]any{
			"available": observation.Status == "healthy", "message": observation.Detail, "nextAction": observation.NextAction,
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

func NewMux(workflowEngine *workflow_engine_api_handler.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", http_config.KernelHandler(HealthCheck))
	mux.HandleFunc("GET /akoflow-api/instance/", http_config.KernelHandler(workflowEngine.GetInstance))
	mux.HandleFunc("GET /akoflow-api/preflight/", http_config.KernelHandler(Preflight))
	mux.HandleFunc("GET /akoflow-api/installation-health/", http_config.KernelHandler(workflowEngine.InstallationHealth))
	mux.HandleFunc("GET /akoflow-api/support-observations/", http_config.KernelHandler(workflowEngine.SupportObservations))
	mux.HandleFunc("GET /akoflow-api/search/", http_config.KernelHandler(workflowEngine.Search))
	mux.HandleFunc("GET /akoflow-api/audit-events/facets/", http_config.KernelHandler(workflowEngine.AuditFacets))
	mux.HandleFunc("GET /akoflow-api/audit-events/summary/", http_config.KernelHandler(workflowEngine.AuditSummary))
	mux.HandleFunc("GET /akoflow-api/audit-events/", http_config.KernelHandler(workflowEngine.ListAuditEvents))
	mux.HandleFunc("POST /akoflow-api/provenance/sql/", http_config.KernelHandler(workflowEngine.QueryProvenanceSQL))
	mux.HandleFunc("GET /akoflow-api/provenance/sql/schema/", http_config.KernelHandler(workflowEngine.GetProvenanceSchema))
	mux.HandleFunc("POST /akoflow-api/provenance/sql/explain/", http_config.KernelHandler(workflowEngine.ExplainProvenanceSQL))
	registerHarnessRoutes(mux, workflowEngine)
	registerConsoleRoutes(mux, workflowEngine)
	registerSSHKeyRoutes(mux, workflowEngine)
	mux.HandleFunc("POST /akoflow-api/kubernetes-tokens/", http_config.KernelHandler(workflowEngine.SaveKubernetesToken))
	mux.HandleFunc("PUT /akoflow-api/instance/", http_config.KernelHandler(workflowEngine.SaveInstance))
	mux.HandleFunc("POST /akoflow-api/factory-reset/", http_config.KernelHandler(workflowEngine.FactoryReset))
	registerInstanceArchiveRoutes(mux, workflowEngine)
	mux.HandleFunc("GET /akoflow-api/user-preferences/{clientId}/", http_config.KernelHandler(workflowEngine.GetUserPreferences))
	mux.HandleFunc("PUT /akoflow-api/user-preferences/{clientId}/", http_config.KernelHandler(workflowEngine.SaveUserPreferences))

	mux.HandleFunc("POST /akoflow-api/environments/", http_config.KernelHandler(workflowEngine.CreateEnvironment))
	mux.HandleFunc("GET /akoflow-api/environments/", http_config.KernelHandler(workflowEngine.ListEnvironments))
	mux.HandleFunc("GET /akoflow-api/environments/{environmentId}/", http_config.KernelHandler(workflowEngine.GetEnvironment))
	mux.HandleFunc("GET /akoflow-api/environments/{environmentId}/cloud-capacity-targets/", http_config.KernelHandler(workflowEngine.ListCloudCapacityTargets))
	mux.HandleFunc("POST /akoflow-api/environments/{environmentId}/cloud-capacity-targets/", http_config.KernelHandler(workflowEngine.CreateCloudCapacityTarget))
	mux.HandleFunc("DELETE /akoflow-api/cloud-capacity-targets/{targetId}/", http_config.KernelHandler(workflowEngine.DeleteCloudCapacityTarget))
	mux.HandleFunc("GET /akoflow-api/environments/{environmentId}/cloud-instances/", http_config.KernelHandler(workflowEngine.ListCloudInstances))
	mux.HandleFunc("POST /akoflow-api/environments/{environmentId}/cloud-instances/", http_config.KernelHandler(workflowEngine.ProvisionCloudInstance))
	mux.HandleFunc("POST /akoflow-api/environments/{environmentId}/cloud-provisioning/", http_config.KernelHandler(workflowEngine.StartCloudProvisioning))
	mux.HandleFunc("GET /akoflow-api/cloud-instances/{instanceId}/provisioning-log/", http_config.KernelHandler(workflowEngine.GetCloudProvisioningLog))
	mux.HandleFunc("GET /akoflow-api/cloud-instances/{instanceId}/", http_config.KernelHandler(workflowEngine.GetCloudInstance))
	mux.HandleFunc("POST /akoflow-api/cloud-instances/{instanceId}/configure/", http_config.KernelHandler(workflowEngine.ConfigureCloudInstance))
	mux.HandleFunc("POST /akoflow-api/cloud-instances/{instanceId}/destroy/", http_config.KernelHandler(workflowEngine.DestroyCloudInstance))
	mux.HandleFunc("POST /akoflow-api/cloud-instances/{instanceId}/start/", http_config.KernelHandler(workflowEngine.StartCloudInstance))
	mux.HandleFunc("POST /akoflow-api/cloud-instances/{instanceId}/stop/", http_config.KernelHandler(workflowEngine.StopCloudInstance))
	mux.HandleFunc("POST /akoflow-api/cloud-instances/{instanceId}/validate/", http_config.KernelHandler(workflowEngine.ValidateCloudInstance))
	mux.HandleFunc("GET /akoflow-api/cloud-operations/", http_config.KernelHandler(workflowEngine.ListCloudOperations))
	mux.HandleFunc("GET /akoflow-api/cloud-operations/{operationId}/", http_config.KernelHandler(workflowEngine.GetCloudOperation))
	mux.HandleFunc("POST /akoflow-api/cloud-operations/{operationId}/reconcile-orphan/", http_config.KernelHandler(workflowEngine.ReconcileOrphanCloudOperation))
	mux.HandleFunc("GET /akoflow-api/cloud-operations/{operationId}/events/", http_config.KernelHandler(workflowEngine.ListCloudOperationEvents))
	mux.HandleFunc("GET /akoflow-api/machine-configurations/", http_config.KernelHandler(workflowEngine.ListMachineConfigurations))
	mux.HandleFunc("POST /akoflow-api/machine-configurations/", http_config.KernelHandler(workflowEngine.CreateMachineConfiguration))
	mux.HandleFunc("GET /akoflow-api/machine-configurations/{configurationId}/", http_config.KernelHandler(workflowEngine.GetMachineConfiguration))
	mux.HandleFunc("POST /akoflow-api/machine-configurations/{configurationId}/versions/", http_config.KernelHandler(workflowEngine.CreateMachineConfigurationVersion))
	mux.HandleFunc("POST /akoflow-api/machine-configuration-validations/", http_config.KernelHandler(workflowEngine.ValidateMachineConfiguration))
	mux.HandleFunc("POST /akoflow-api/cloud-credentials/", http_config.KernelHandler(workflowEngine.SaveCloudCredential))
	mux.HandleFunc("POST /akoflow-api/cloud-credentials/validate/", http_config.KernelHandler(workflowEngine.ValidateCloudCredential))
	mux.HandleFunc("POST /akoflow-api/environments/{environmentId}/cloud-catalog/refresh/", http_config.KernelHandler(workflowEngine.RefreshCloudCatalog))
	mux.HandleFunc("GET /akoflow-api/environments/{environmentId}/cloud-catalog/", http_config.KernelHandler(workflowEngine.GetCloudCatalog))
	mux.HandleFunc("PUT /akoflow-api/environments/{environmentId}/", http_config.KernelHandler(workflowEngine.ReplaceEnvironment))
	mux.HandleFunc("DELETE /akoflow-api/environments/{environmentId}/", http_config.KernelHandler(workflowEngine.DeleteEnvironment))
	mux.HandleFunc("GET /akoflow-api/environments/{environmentId}/storages/", http_config.KernelHandler(workflowEngine.ListStorages))
	mux.HandleFunc("GET /akoflow-api/storages/{storageId}/roots/", http_config.KernelHandler(workflowEngine.StorageRoots))
	mux.HandleFunc("GET /akoflow-api/storages/{storageId}/workspace-budget/", http_config.KernelHandler(workflowEngine.WorkspaceStorageBudget))
	mux.HandleFunc("GET /akoflow-api/storages/{storageId}/entries/", http_config.KernelHandler(workflowEngine.BrowseStorage))
	mux.HandleFunc("DELETE /akoflow-api/storages/{storageId}/entries/", http_config.KernelHandler(workflowEngine.DeleteStorageEntry))
	mux.HandleFunc("GET /akoflow-api/storages/{storageId}/entry/", http_config.KernelHandler(workflowEngine.StatStorageEntry))
	mux.HandleFunc("GET /akoflow-api/storages/{storageId}/stat/", http_config.KernelHandler(workflowEngine.StatStorageEntry))
	mux.HandleFunc("POST /akoflow-api/storages/{storageId}/downloads/", http_config.KernelHandler(workflowEngine.CreateDownload))
	mux.HandleFunc("POST /akoflow-api/storages/{storageId}/checksum/", http_config.KernelHandler(workflowEngine.ChecksumStorageEntry))
	mux.HandleFunc("POST /akoflow-api/storages/{storageId}/copies/", http_config.KernelHandler(workflowEngine.CopyStorageEntry))
	mux.HandleFunc("POST /akoflow-api/storages/{storageId}/archives/", http_config.KernelHandler(workflowEngine.ArchiveStorageDirectory))
	mux.HandleFunc("POST /akoflow-api/storages/{storageId}/promote-data/", http_config.KernelHandler(workflowEngine.PromoteStorageData))
	mux.HandleFunc("POST /akoflow-api/storages/{storageId}/promote-artifact/", http_config.KernelHandler(workflowEngine.PromoteStorageArtifact))
	mux.HandleFunc("GET /akoflow-api/storages/{storageId}/index-runs/", http_config.KernelHandler(workflowEngine.ListStorageIndexRuns))
	mux.HandleFunc("POST /akoflow-api/storages/{storageId}/index-runs/", http_config.KernelHandler(workflowEngine.StartStorageIndex))
	mux.HandleFunc("GET /akoflow-api/storage-downloads/{downloadId}/", http_config.KernelHandler(workflowEngine.GetDownload))
	mux.HandleFunc("GET /akoflow-api/storage-downloads/{downloadId}/content/", workflowEngine.StreamDownload)
	mux.HandleFunc("POST /akoflow-api/environment-connections/{connectionId}/health/", http_config.KernelHandler(workflowEngine.CheckEnvironmentConnection))
	mux.HandleFunc("POST /akoflow-api/connection-tests/", http_config.KernelHandler(workflowEngine.TestEnvironmentConnection))
	mux.HandleFunc("GET /akoflow-api/environment-connections/{connectionId}/deletion/", http_config.KernelHandler(workflowEngine.EnvironmentConnectionDeletion))
	mux.HandleFunc("DELETE /akoflow-api/environment-connections/{connectionId}/", http_config.KernelHandler(workflowEngine.EnvironmentConnectionDeletion))
	mux.HandleFunc("PUT /akoflow-api/environment-connections/{connectionId}/", http_config.KernelHandler(workflowEngine.UpdateEnvironmentConnection))
	mux.HandleFunc("POST /akoflow-api/environment-connections/{connectionId}/discover/", http_config.KernelHandler(workflowEngine.DiscoverEnvironmentConnection))
	mux.HandleFunc("GET /akoflow-api/environment-connections/{connectionId}/history/", http_config.KernelHandler(workflowEngine.ListEnvironmentConnectionHistory))
	mux.HandleFunc("GET /akoflow-api/resources/", http_config.KernelHandler(workflowEngine.ListResources))
	mux.HandleFunc("GET /akoflow-api/artifact-locations/", http_config.KernelHandler(workflowEngine.ListArtifactLocations))
	mux.HandleFunc("GET /akoflow-api/artifacts/", http_config.KernelHandler(workflowEngine.ListArtifacts))
	mux.HandleFunc("GET /akoflow-api/artifact-materializations/", http_config.KernelHandler(workflowEngine.ListArtifactMaterializations))
	mux.HandleFunc("POST /akoflow-api/artifact-materializations/", http_config.KernelHandler(workflowEngine.SaveArtifactMaterialization))
	mux.HandleFunc("POST /akoflow-api/artifacts/inspect/", http_config.KernelHandler(workflowEngine.InspectArtifactImage))
	mux.HandleFunc("POST /akoflow-api/artifacts/recipe/", http_config.KernelHandler(workflowEngine.RegisterArtifactRecipe))
	mux.HandleFunc("POST /akoflow-api/build-contexts/", http_config.KernelHandler(workflowEngine.SaveBuildContext))
	mux.HandleFunc("POST /akoflow-api/artifact-builds/", http_config.KernelHandler(workflowEngine.CreateArtifactBuild))
	mux.HandleFunc("POST /akoflow-api/artifacts/docker/", http_config.KernelHandler(workflowEngine.RegisterDockerArtifact))
	mux.HandleFunc("GET /akoflow-api/docker-hub/search/", http_config.KernelHandler(workflowEngine.SearchDockerHub))
	mux.HandleFunc("GET /akoflow-api/docker-hub/tags/", http_config.KernelHandler(workflowEngine.DockerHubTags))
	mux.HandleFunc("GET /akoflow-api/artifact-builds/{buildId}/", http_config.KernelHandler(workflowEngine.GetArtifactBuild))
	mux.HandleFunc("GET /akoflow-api/artifacts/{artifactId}/builds/", http_config.KernelHandler(workflowEngine.ListArtifactBuilds))
	mux.HandleFunc("GET /akoflow-api/artifact-builds/{buildId}/runs/", http_config.KernelHandler(workflowEngine.ListBuildRuns))
	mux.HandleFunc("POST /akoflow-api/artifact-builds/{buildId}/runs/", http_config.KernelHandler(workflowEngine.StartArtifactBuildRun))
	mux.HandleFunc("GET /akoflow-api/build-runs/{runId}/", http_config.KernelHandler(workflowEngine.GetBuildRun))
	mux.HandleFunc("GET /akoflow-api/build-runs/{runId}/output/", workflowEngine.StreamBuildOutput)
	mux.HandleFunc("GET /akoflow-api/resources/{resourceId}/", http_config.KernelHandler(workflowEngine.GetResource))
	mux.HandleFunc("GET /akoflow-api/resources/{resourceId}/snapshot/", http_config.KernelHandler(workflowEngine.GetResourceSnapshot))
	mux.HandleFunc("POST /akoflow-api/resources/", http_config.KernelHandler(workflowEngine.CreateResource))
	mux.HandleFunc("POST /akoflow-api/network-topologies/", http_config.KernelHandler(workflowEngine.CreateNetworkTopology))
	mux.HandleFunc("GET /akoflow-api/network-topologies/", http_config.KernelHandler(workflowEngine.ListNetworkTopologies))
	mux.HandleFunc("GET /akoflow-api/network-topologies/{topologyId}/", http_config.KernelHandler(workflowEngine.GetNetworkTopology))
	mux.HandleFunc("POST /akoflow-api/execution-scopes/", http_config.KernelHandler(workflowEngine.CreateExecutionScope))
	mux.HandleFunc("GET /akoflow-api/execution-scopes/", http_config.KernelHandler(workflowEngine.ListExecutionScopes))
	mux.HandleFunc("GET /akoflow-api/execution-scopes/{scopeId}/", http_config.KernelHandler(workflowEngine.GetExecutionScope))
	mux.HandleFunc("DELETE /akoflow-api/execution-scopes/{scopeId}/", http_config.KernelHandler(workflowEngine.DeleteExecutionScope))
	registerWorkflowRoutes(mux, workflowEngine)
	registerPlanningRoutes(mux, workflowEngine)
	registerExecutionRoutes(mux, workflowEngine)
	return mux
}

func registerInstanceArchiveRoutes(mux *http.ServeMux, workflowEngine *workflow_engine_api_handler.Handler) {
	mux.HandleFunc("GET /akoflow-api/instances/", http_config.KernelHandler(workflowEngine.ListArchiveInstances))
	mux.HandleFunc("GET /akoflow-api/instances/default/backups/", http_config.KernelHandler(workflowEngine.GetBackups))
	mux.HandleFunc("PUT /akoflow-api/instances/default/backups/", http_config.KernelHandler(workflowEngine.ConfigureBackups))
	mux.HandleFunc("POST /akoflow-api/instances/default/backups/", http_config.KernelHandler(workflowEngine.CreateBackup))
	mux.HandleFunc("POST /akoflow-api/instance-backup-imports/{$}", http_config.KernelHandler(workflowEngine.ImportManagedBackup))
	mux.HandleFunc("GET /akoflow-api/instances/default/restore/", http_config.KernelHandler(workflowEngine.GetRestoreResult))
	mux.HandleFunc("GET /akoflow-api/instance-restorations/{instanceId}/preview/{$}", http_config.KernelHandler(workflowEngine.PreviewRestore))
	mux.HandleFunc("POST /akoflow-api/instance-restorations/{instanceId}/{$}", http_config.KernelHandler(workflowEngine.ScheduleRestore))
	mux.HandleFunc("GET /akoflow-api/instances/default/export/", workflowEngine.ExportArchiveInstance)
	mux.HandleFunc("POST /akoflow-api/instances/import/", http_config.KernelHandler(workflowEngine.ImportArchiveInstance))
	mux.HandleFunc("POST /akoflow-api/instance-activations/{instanceId}/", http_config.KernelHandler(workflowEngine.ActivateArchiveInstance))
}

func registerPlanningRoutes(mux *http.ServeMux, workflowEngine *workflow_engine_api_handler.Handler) {
	mux.HandleFunc("POST /akoflow-api/schedule-plans/", http_config.KernelHandler(workflowEngine.CreatePlan))
	mux.HandleFunc("POST /akoflow-api/schedule-plans/import/", http_config.KernelHandler(workflowEngine.ImportPlan))
	mux.HandleFunc("GET /akoflow-api/schedule-plans/", http_config.KernelHandler(workflowEngine.ListPlans))
	mux.HandleFunc("GET /akoflow-api/schedule-plans/{planId}/", http_config.KernelHandler(workflowEngine.GetPlan))
	mux.HandleFunc("GET /akoflow-api/scheduling-algorithms/", http_config.KernelHandler(workflowEngine.ListSchedulerLibrary))
	mux.HandleFunc("POST /akoflow-api/scheduling-algorithms/validate/", http_config.KernelHandler(workflowEngine.ValidateSchedulerSource))
	mux.HandleFunc("GET /akoflow-api/scheduling-algorithms/template/", http_config.KernelHandler(workflowEngine.SchedulerTemplate))
	mux.HandleFunc("GET /akoflow-api/scheduling-algorithms/{algorithmId}/", http_config.KernelHandler(workflowEngine.GetSchedulerLibrary))
	mux.HandleFunc("POST /akoflow-api/scheduling-algorithms/", http_config.KernelHandler(workflowEngine.SaveSchedulerPlugin))
	mux.HandleFunc("PUT /akoflow-api/scheduling-algorithms/{algorithmId}/", http_config.KernelHandler(workflowEngine.SaveSchedulerPlugin))
	mux.HandleFunc("GET /akoflow-api/planning-algorithms/", http_config.KernelHandler(workflowEngine.ListPlanningAlgorithms))
	mux.HandleFunc("POST /akoflow-api/planning-sessions/", http_config.KernelHandler(workflowEngine.CreatePlanningSession))
	mux.HandleFunc("GET /akoflow-api/planning-sessions/", http_config.KernelHandler(workflowEngine.ListPlanningSessions))
	mux.HandleFunc("GET /akoflow-api/planning-sessions/{sessionId}/", http_config.KernelHandler(workflowEngine.GetPlanningSession))
	mux.HandleFunc("POST /akoflow-api/planning-sessions/{sessionId}/cancel/", http_config.KernelHandler(workflowEngine.CancelPlanningSession))
	mux.HandleFunc("GET /akoflow-api/planning-sessions/{sessionId}/candidates/", http_config.KernelHandler(workflowEngine.ListPlanningCandidates))
	mux.HandleFunc("GET /akoflow-api/planning-sessions/{sessionId}/candidates/{candidateId}/", http_config.KernelHandler(workflowEngine.GetPlanningCandidate))
	mux.HandleFunc("POST /akoflow-api/planning-sessions/{sessionId}/candidates/{candidateId}/select/", http_config.KernelHandler(workflowEngine.SelectPlanningCandidate))
}

func registerExecutionRoutes(mux *http.ServeMux, workflowEngine *workflow_engine_api_handler.Handler) {
	mux.HandleFunc("GET /akoflow-api/execution-schedules/", http_config.KernelHandler(workflowEngine.ListExecutionSchedules))
	mux.HandleFunc("POST /akoflow-api/execution-schedules/", http_config.KernelHandler(workflowEngine.CreateExecutionSchedule))
	mux.HandleFunc("PATCH /akoflow-api/execution-schedules/{scheduleId}/", http_config.KernelHandler(workflowEngine.UpdateExecutionSchedule))
	mux.HandleFunc("POST /akoflow-api/execution-preflights/", http_config.KernelHandler(workflowEngine.CreateExecutionPreflight))
	mux.HandleFunc("GET /akoflow-api/execution-preflights/{preflightId}/", http_config.KernelHandler(workflowEngine.GetExecutionPreflight))
	mux.HandleFunc("POST /akoflow-api/execution-runs/", http_config.KernelHandler(workflowEngine.CreateExecution))
	mux.HandleFunc("GET /akoflow-api/execution-runs/", http_config.KernelHandler(workflowEngine.ListExecutions))
	mux.HandleFunc("GET /akoflow-api/generated-data/", http_config.KernelHandler(workflowEngine.ListGeneratedData))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/", http_config.KernelHandler(workflowEngine.GetExecution))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/status/", http_config.KernelHandler(workflowEngine.GetExecutionStatus))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/logs/", http_config.KernelHandler(workflowEngine.GetExecutionLogs))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/artifacts/", http_config.KernelHandler(workflowEngine.GetExecutionArtifacts))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/events/", http_config.KernelHandler(workflowEngine.GetExecutionEvents))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/activities/{activityId}/", http_config.KernelHandler(workflowEngine.GetExecutionActivity))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/activities/{activityId}/test-preview/", http_config.KernelHandler(workflowEngine.GetActivityTestPreview))
	mux.HandleFunc("POST /akoflow-api/execution-runs/{runId}/activities/{activityId}/test/", http_config.KernelHandler(workflowEngine.CreateActivityTest))
	mux.HandleFunc("POST /akoflow-api/execution-runs/{runId}/cancel/", http_config.KernelHandler(workflowEngine.CancelExecution))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/recovery/", http_config.KernelHandler(workflowEngine.GetExecutionRecovery))
	mux.HandleFunc("POST /akoflow-api/execution-runs/{runId}/recovery/", http_config.KernelHandler(workflowEngine.RecoverExecution))
	mux.HandleFunc("POST /akoflow-api/execution-runs/{runId}/preserve-cloud-workspaces/", http_config.KernelHandler(workflowEngine.PreserveCancelledCloudWorkspaces))
	mux.HandleFunc("POST /akoflow-api/execution-runs/{runId}/activities/{activityId}/release/", http_config.KernelHandler(workflowEngine.ReleaseExecutionActivity))
	mux.HandleFunc("POST /akoflow-api/execution-runs/{runId}/activities/{activityId}/interrupt/", http_config.KernelHandler(workflowEngine.InterruptExecutionActivity))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/activity-metrics/", http_config.KernelHandler(workflowEngine.ListActivityMetricSummaries))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/activities/{activityId}/metrics/", http_config.KernelHandler(workflowEngine.ListActivityMetricSamples))
	mux.HandleFunc("GET /akoflow-api/execution-runs/{runId}/activities/{activityId}/metrics/summary/", http_config.KernelHandler(workflowEngine.GetActivityMetricSummary))
}

func Serve(ctx context.Context, address string, workflowEngine *workflow_engine_api_handler.Handler, auditStore ports.AuditStore, gates ...*RuntimeUpdateGate) error {
	settings := config.Load()
	return ServeSecure(ctx, address, workflowEngine, SecurityOptions{
		BearerToken: settings.APIToken, AllowedOrigins: settings.APIAllowedOrigins,
		LoopbackOnly: !isLoopbackAddress(address) && settings.APIToken == "",
	}, auditStore, gates...)
}

func ServeSecure(ctx context.Context, address string, workflowEngine *workflow_engine_api_handler.Handler, security SecurityOptions, auditStore ports.AuditStore, gates ...*RuntimeUpdateGate) error {
	if auditStore == nil {
		return fmt.Errorf("audit store is required")
	}
	auditDB, err := database.Open(filepath.Join(filepath.Dir(instancearchive.ResolveDatabasePath()), "request-audit.db"))
	if err != nil {
		return err
	}
	defer auditDB.Close()
	audit, err := requestaudit.New(auditDB)
	if err != nil {
		return err
	}
	cleanupCtx, stopCleanup := context.WithCancel(ctx)
	cleanupDone := make(chan struct{})
	go func() { defer close(cleanupDone); audit.RunCleanup(cleanupCtx) }()
	defer func() { stopCleanup(); <-cleanupDone }()
	routes := NewMux(workflowEngine)
	var handler http.Handler = AllowCORSFor(SecureAPI(audit.Routes(readOnlyAPI(jsonUnmatchedRoutes(routes), workflowEngine)), security), security.AllowedOrigins)

	settings := config.Load()
	auditStore = telemetryAuditStore(cleanupCtx, auditStore, routes, security)
	handler, closeMCP, err := managedMCPRoutes(handler, address, security, settings, auditStore, workflowEngine)
	if err != nil {
		return err
	}
	defer closeMCP()
	handler, err = managedHubRoutes(handler, routes, security, workflowEngine.IsReadOnly(), workflowEngine.ConfigureHubPlanningHistory)
	if err != nil {
		return err
	}
	handler = AuditAccess(handler, routes, auditStore)

	handler = audit.Middleware(handler, func(r *http.Request) string {
		if security.BearerToken != "" && validBearer(r, security.BearerToken) {
			return "authenticated API token"
		}
		if r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") {
			return "MCP transport (separate authentication)"
		}
		if security.BearerToken != "" && !isPublicBootstrapRequest(r) {
			return "unauthenticated"
		}
		return "anonymous"
	})
	for _, gate := range gates {
		handler = gate.Wrap(handler, security.BearerToken)
	}
	server := &http.Server{Addr: address, Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	shutdownDone := make(chan struct{})
	go func() { shutdownWhenCanceled(ctx, server); close(shutdownDone) }()
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		<-shutdownDone
		return nil
	}
	return err
}

func readOnlyAPI(next http.Handler, workflowEngine *workflow_engine_api_handler.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		activation := r.Method == http.MethodPost &&
			strings.HasPrefix(r.URL.Path, "/akoflow-api/instance-activations/")
		if workflowEngine.IsReadOnly() && r.Method != http.MethodGet && !activation {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusLocked)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "the selected instance is a read-only snapshot"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func shutdownWhenCanceled(ctx context.Context, server *http.Server) {
	<-ctx.Done()
	shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownContext)
}

func newMCPHandler(address string, security SecurityOptions, settings config.Settings, auditStores ...ports.AuditStore) (http.Handler, func(), error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, nil, err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	var auditStore ports.AuditStore
	if len(auditStores) > 0 {
		auditStore = auditStores[0]
	}
	bridge, err := mcpbridge.New(mcpbridge.Options{
		Audit:          auditStore,
		APIURL:         "http://" + net.JoinHostPort(host, port) + "/akoflow-api",
		APIToken:       security.BearerToken,
		Permissions:    mcpbridge.Permission(settings.MCPPermissions),
		StateDirectory: settings.MCPStateDirectory,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("MCP configuration: %w", err)
	}
	handler, err := bridge.HTTPHandler(mcpbridge.HTTPOptionsFromEnvironment(settings.MCPToken, settings.MCPAllowedOrigins))
	if err != nil {
		bridge.Close()
		return nil, nil, err
	}
	return handler, func() { bridge.Close() }, nil
}
func registerConsoleRoutes(mux *http.ServeMux, workflowEngine *workflow_engine_api_handler.Handler) {
	mux.HandleFunc("GET /akoflow-api/console-commands/", http_config.KernelHandler(workflowEngine.ListConsoleCommands))
	mux.HandleFunc("POST /akoflow-api/console-commands/", http_config.KernelHandler(workflowEngine.ExecuteConsoleCommand))
	mux.HandleFunc("POST /akoflow-api/console-sessions/", http_config.KernelHandler(workflowEngine.OpenConsoleSession))
	mux.HandleFunc("GET /akoflow-api/console-sessions/", http_config.KernelHandler(workflowEngine.ListConsoleSessions))
	mux.HandleFunc("DELETE /akoflow-api/console-sessions/{sessionId}/", http_config.KernelHandler(workflowEngine.CloseConsoleSession))
	mux.HandleFunc("GET /akoflow-api/console-sessions/{sessionId}/log/", http_config.KernelHandler(workflowEngine.ExportConsoleSessionLog))
	mux.HandleFunc("GET /akoflow-api/console-sessions/{sessionId}/stream/", workflowEngine.StreamConsoleSession)
}

func registerSSHKeyRoutes(mux *http.ServeMux, workflowEngine *workflow_engine_api_handler.Handler) {
	mux.HandleFunc("GET /akoflow-api/ssh-keys/", http_config.KernelHandler(workflowEngine.ListSSHKeys))
	mux.HandleFunc("POST /akoflow-api/ssh-keys/", http_config.KernelHandler(workflowEngine.GenerateSSHKey))
	mux.HandleFunc("POST /akoflow-api/ssh-keys/import/", http_config.KernelHandler(workflowEngine.ImportSSHKey))
}

func registerWorkflowRoutes(mux *http.ServeMux, workflowEngine *workflow_engine_api_handler.Handler) {
	mux.HandleFunc("POST /akoflow-api/shell-command-validations/", http_config.KernelHandler(workflowEngine.ValidateShellCommand))
	mux.HandleFunc("GET /akoflow-api/activity-presets/{$}", http_config.KernelHandler(workflowEngine.ListActivityPresets))
	mux.HandleFunc("POST /akoflow-api/workflow-definitions/", http_config.KernelHandler(workflowEngine.CreateWorkflow))
	mux.HandleFunc("POST /akoflow-api/workflow-definition-actions/revise/{workflowId}/{baseVersion}/", http_config.KernelHandler(workflowEngine.ReviseWorkflow))
	mux.HandleFunc("POST /akoflow-api/workflow-definitions/preview/", http_config.KernelHandler(workflowEngine.PreviewWorkflow))
	mux.HandleFunc("POST /akoflow-api/workflow-definitions/import/", http_config.KernelHandler(workflowEngine.CreateWorkflow))
	mux.HandleFunc("GET /akoflow-api/workflow-definitions/", http_config.KernelHandler(workflowEngine.ListWorkflows))
	mux.HandleFunc("GET /akoflow-api/workflow-versions/{versionId}/", http_config.KernelHandler(workflowEngine.GetWorkflowVersion))
	mux.HandleFunc("GET /akoflow-api/schedule-plans/{planId}/context/", http_config.KernelHandler(workflowEngine.GetPlanContext))
	mux.HandleFunc("PUT /akoflow-api/workflow-definitions/{workflowId}/archive/", http_config.KernelHandler(workflowEngine.SetWorkflowArchived))
	mux.HandleFunc("PUT /akoflow-api/workflow-definitions/{workflowId}/file-retention/", http_config.KernelHandler(workflowEngine.SaveWorkflowFileRetention))
	mux.HandleFunc("GET /akoflow-api/workflow-definitions/{workflowId}/", http_config.KernelHandler(workflowEngine.GetWorkflow))
	mux.HandleFunc("GET /akoflow-api/workflow-definitions/{workflowId}/export/", http_config.KernelHandler(workflowEngine.ExportWorkflow))
	mux.HandleFunc("POST /akoflow-api/workflow-definition-actions/duplicate/{workflowId}/", http_config.KernelHandler(workflowEngine.DuplicateWorkflow))
}
