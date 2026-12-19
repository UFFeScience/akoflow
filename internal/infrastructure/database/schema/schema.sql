CREATE TABLE system_instance (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		organization TEXT NOT NULL DEFAULT '',
		location TEXT NOT NULL DEFAULT '',
		transfer_buffer_bytes INTEGER NOT NULL DEFAULT 8388608,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
CREATE TABLE user_preferences (
		client_id TEXT PRIMARY KEY,
		theme TEXT NOT NULL DEFAULT 'light' CHECK(theme IN ('light', 'dark')),
		animations_enabled INTEGER NOT NULL DEFAULT 1 CHECK(animations_enabled IN (0, 1)),
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
CREATE TABLE environments (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'defined',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
CREATE TABLE environment_connections (
		id TEXT PRIMARY KEY,
		environment_id TEXT NOT NULL REFERENCES environments(id),
		name TEXT NOT NULL,
		type TEXT NOT NULL,
		endpoint TEXT NOT NULL DEFAULT '',
		username TEXT NOT NULL DEFAULT '',
		credential_ref TEXT NOT NULL DEFAULT '',
		configuration TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(environment_id, name)
	);
CREATE TABLE environment_versions (
		id TEXT PRIMARY KEY,
		environment_id TEXT NOT NULL REFERENCES environments(id),
		version INTEGER NOT NULL,
		status TEXT NOT NULL,
		network_model TEXT NOT NULL,
		interference_model TEXT NOT NULL,
		cost_model TEXT NOT NULL,
		configuration_hash TEXT NOT NULL,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		published_at DATETIME,
		UNIQUE(environment_id, version)
	);
CREATE TABLE environment_runtimes (
		id TEXT PRIMARY KEY,
		environment_version_id TEXT NOT NULL REFERENCES environment_versions(id),
		name TEXT NOT NULL,
		driver TEXT NOT NULL CHECK(driver IN ('slurm', 'kubernetes', 'ssh', 'local', 'serverless', 'simgrid', 'cloud')),
		mode TEXT NOT NULL CHECK(mode IN ('execution', 'simulation')),
		role TEXT NOT NULL DEFAULT '',
		configuration TEXT NOT NULL DEFAULT '{}',
		UNIQUE(environment_version_id, name),
		UNIQUE(id, environment_version_id)
	);
CREATE TABLE environment_runtime_capabilities (
	runtime_id TEXT PRIMARY KEY REFERENCES environment_runtimes(id) ON DELETE CASCADE,
	capabilities TEXT NOT NULL DEFAULT '{}'
	);
CREATE TABLE discovery_runs (
		id TEXT PRIMARY KEY,
		environment_version_id TEXT NOT NULL REFERENCES environment_versions(id),
		provider TEXT NOT NULL,
		status TEXT NOT NULL,
		resources_found INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '',
		started_at DATETIME NOT NULL,
		finished_at DATETIME
	);
CREATE TABLE resources (
		id TEXT PRIMARY KEY,
		environment_version_id TEXT NOT NULL REFERENCES environment_versions(id),
		execution_target TEXT NOT NULL DEFAULT 'batch'
			CHECK(execution_target IN ('batch', 'direct', 'provisioned')),
		parent_resource_id TEXT REFERENCES resources(id),
		type TEXT NOT NULL,
		name TEXT NOT NULL,
		provider_id TEXT NOT NULL,
		tier TEXT NOT NULL DEFAULT '',
		region TEXT NOT NULL DEFAULT '',
		zone TEXT NOT NULL DEFAULT '',
		architecture TEXT NOT NULL DEFAULT '',
		cpu_cores INTEGER NOT NULL DEFAULT 0,
		cpu_capacity REAL NOT NULL DEFAULT 0,
		memory_bytes INTEGER NOT NULL DEFAULT 0,
		storage_bytes INTEGER NOT NULL DEFAULT 0,
		compute_speedup REAL NOT NULL DEFAULT 1,
		price_per_second REAL NOT NULL DEFAULT 0,
		boot_overhead_seconds REAL NOT NULL DEFAULT 0,
		container_overhead_seconds REAL NOT NULL DEFAULT 0,
		schedulable INTEGER NOT NULL DEFAULT 1,
		metadata TEXT NOT NULL DEFAULT '{}',
		UNIQUE(environment_version_id, provider_id)
	);
CREATE TABLE resource_runtime_bindings (
		resource_id TEXT NOT NULL REFERENCES resources(id) ON DELETE CASCADE,
		runtime_id TEXT NOT NULL REFERENCES environment_runtimes(id) ON DELETE CASCADE,
		enabled INTEGER NOT NULL DEFAULT 1,
		configuration TEXT NOT NULL DEFAULT '{}',
		PRIMARY KEY(resource_id, runtime_id)
	);
CREATE TABLE resource_snapshots (
		id TEXT PRIMARY KEY,
		resource_id TEXT NOT NULL REFERENCES resources(id),
		captured_at DATETIME NOT NULL,
		available INTEGER NOT NULL,
		cpu_used REAL NOT NULL DEFAULT 0,
		memory_used_bytes INTEGER NOT NULL DEFAULT 0,
		network_in_bps REAL NOT NULL DEFAULT 0,
		network_out_bps REAL NOT NULL DEFAULT 0,
		disk_read_bps REAL NOT NULL DEFAULT 0,
		disk_write_bps REAL NOT NULL DEFAULT 0,
		queue_length INTEGER NOT NULL DEFAULT 0,
		metadata TEXT NOT NULL DEFAULT '{}'
	);
CREATE TABLE resource_relations (
		environment_version_id TEXT NOT NULL REFERENCES environment_versions(id),
		source_resource_id TEXT NOT NULL REFERENCES resources(id) ON DELETE CASCADE,
		target_resource_id TEXT NOT NULL REFERENCES resources(id) ON DELETE CASCADE,
		relation_type TEXT NOT NULL CHECK(relation_type IN ('contains', 'member_of', 'accessible_via')),
		metadata TEXT NOT NULL DEFAULT '{}',
		PRIMARY KEY(source_resource_id, target_resource_id, relation_type),
		CHECK(source_resource_id <> target_resource_id)
	);
CREATE TABLE execution_scopes (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		network_topology_id TEXT,
		metadata TEXT NOT NULL DEFAULT '{}'
	);
CREATE TABLE execution_scope_environments (
		execution_scope_id TEXT NOT NULL REFERENCES execution_scopes(id) ON DELETE CASCADE,
		environment_version_id TEXT NOT NULL REFERENCES environment_versions(id),
		PRIMARY KEY(execution_scope_id, environment_version_id)
	);
CREATE TABLE network_topologies (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		version INTEGER NOT NULL CHECK(version > 0),
		execution_scope_id TEXT NOT NULL REFERENCES execution_scopes(id),
		metadata TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
CREATE TABLE network_links (
		id TEXT PRIMARY KEY,
		topology_id TEXT NOT NULL REFERENCES network_topologies(id) ON DELETE CASCADE,
		source_resource_id TEXT NOT NULL REFERENCES resources(id),
		target_resource_id TEXT NOT NULL REFERENCES resources(id),
		bandwidth_bits_per_second REAL NOT NULL CHECK(bandwidth_bits_per_second > 0),
		latency_seconds REAL NOT NULL DEFAULT 0 CHECK(latency_seconds >= 0),
		price_per_byte REAL NOT NULL DEFAULT 0 CHECK(price_per_byte >= 0),
		bidirectional INTEGER NOT NULL DEFAULT 1,
		sharing_policy TEXT NOT NULL DEFAULT 'independent',
		max_concurrent_transfers INTEGER NOT NULL DEFAULT 0,
		metadata TEXT NOT NULL DEFAULT '{}',
		UNIQUE(topology_id, source_resource_id, target_resource_id)
	);
CREATE TABLE workflow_definitions (
		id TEXT PRIMARY KEY,
		external_id TEXT NOT NULL UNIQUE,
		name TEXT NOT NULL,
		namespace TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
CREATE TABLE workflow_versions (
		id TEXT PRIMARY KEY,
		workflow_id TEXT NOT NULL REFERENCES workflow_definitions(id),
		version INTEGER NOT NULL,
		definition_hash TEXT NOT NULL,
		raw_definition TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(workflow_id, version)
	);
CREATE TABLE activity_types (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		application TEXT NOT NULL DEFAULT '',
		default_image TEXT NOT NULL DEFAULT '',
		cpu_intensity REAL NOT NULL DEFAULT 0,
		memory_intensity REAL NOT NULL DEFAULT 0,
		io_intensity REAL NOT NULL DEFAULT 0,
		network_intensity REAL NOT NULL DEFAULT 0,
		metadata TEXT NOT NULL DEFAULT '{}'
	);
CREATE TABLE activity_definitions (
		id TEXT PRIMARY KEY,
		workflow_version_id TEXT NOT NULL REFERENCES workflow_versions(id),
		activity_type_id TEXT NOT NULL REFERENCES activity_types(id),
		external_id TEXT NOT NULL,
		name TEXT NOT NULL,
		kind TEXT NOT NULL CHECK(kind IN ('task', 'service', 'interactive')),
		capabilities TEXT NOT NULL,
		command_spec TEXT NOT NULL,
		resource_requirements TEXT NOT NULL,
		service_spec TEXT,
		simulation_spec TEXT,
		policy TEXT NOT NULL,
		priority INTEGER NOT NULL DEFAULT 0,
		metadata TEXT NOT NULL DEFAULT '{}',
		UNIQUE(workflow_version_id, external_id)
	);
CREATE TABLE activity_dependencies (
		activity_id TEXT NOT NULL REFERENCES activity_definitions(id),
		depends_on_activity_id TEXT NOT NULL REFERENCES activity_definitions(id),
		dependency_type TEXT NOT NULL DEFAULT 'control',
		PRIMARY KEY(activity_id, depends_on_activity_id),
		CHECK(activity_id <> depends_on_activity_id)
);
CREATE TABLE workflow_data_dependencies (
	producer_activity_id TEXT NOT NULL REFERENCES activity_definitions(id),
	consumer_activity_id TEXT NOT NULL REFERENCES activity_definitions(id),
	logical_name TEXT NOT NULL,
	size_bytes INTEGER NOT NULL CHECK(size_bytes > 0),
	PRIMARY KEY(producer_activity_id, consumer_activity_id, logical_name),
	CHECK(producer_activity_id <> consumer_activity_id)
);
CREATE TABLE activity_resource_profiles (
		id TEXT PRIMARY KEY,
		activity_type_id TEXT NOT NULL REFERENCES activity_types(id),
		resource_id TEXT NOT NULL REFERENCES resources(id),
		runtime_seconds REAL NOT NULL CHECK(runtime_seconds >= 0),
		runtime_stddev_seconds REAL NOT NULL DEFAULT 0,
		cpu_utilization REAL NOT NULL DEFAULT 0,
		peak_memory_bytes INTEGER NOT NULL DEFAULT 0,
		disk_read_bytes INTEGER NOT NULL DEFAULT 0,
		disk_write_bytes INTEGER NOT NULL DEFAULT 0,
		energy_joules REAL NOT NULL DEFAULT 0,
		source TEXT NOT NULL DEFAULT 'configured',
		sample_size INTEGER NOT NULL DEFAULT 0,
		model_version TEXT NOT NULL DEFAULT '',
		metadata TEXT NOT NULL DEFAULT '{}',
		UNIQUE(activity_type_id, resource_id, model_version)
	);
CREATE TABLE schedule_plans (
		id TEXT PRIMARY KEY,
		workflow_version_id TEXT NOT NULL REFERENCES workflow_versions(id),
		execution_scope_id TEXT NOT NULL REFERENCES execution_scopes(id),
		network_topology_id TEXT REFERENCES network_topologies(id),
		source TEXT NOT NULL CHECK(source IN ('plugin', 'manual', 'imported')),
		algorithm TEXT NOT NULL,
		algorithm_version TEXT NOT NULL DEFAULT '',
		objective TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft',
		deadline_seconds REAL NOT NULL DEFAULT 0,
		budget REAL NOT NULL DEFAULT 0,
		predicted_makespan_seconds REAL NOT NULL DEFAULT 0,
		predicted_cost REAL NOT NULL DEFAULT 0,
		predicted_feasible INTEGER NOT NULL DEFAULT 0,
		configuration TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
CREATE TABLE schedule_plan_assignments (
		id TEXT PRIMARY KEY,
		schedule_plan_id TEXT NOT NULL REFERENCES schedule_plans(id),
		activity_id TEXT NOT NULL REFERENCES activity_definitions(id),
		resource_id TEXT NOT NULL REFERENCES resources(id),
		core_id TEXT NOT NULL DEFAULT '',
		slot_id TEXT NOT NULL DEFAULT '',
		order_on_resource INTEGER NOT NULL,
		priority INTEGER NOT NULL DEFAULT 0,
		predicted_ready_at REAL NOT NULL DEFAULT 0,
		predicted_start_at REAL NOT NULL DEFAULT 0,
		predicted_finish_at REAL NOT NULL DEFAULT 0,
		predicted_runtime_seconds REAL NOT NULL DEFAULT 0,
		predicted_transfer_seconds REAL NOT NULL DEFAULT 0,
		predicted_cost REAL NOT NULL DEFAULT 0,
		metadata TEXT NOT NULL DEFAULT '{}',
		UNIQUE(schedule_plan_id, activity_id),
		UNIQUE(schedule_plan_id, resource_id, core_id, slot_id, order_on_resource)
	);
CREATE TABLE planning_sessions (
		id TEXT PRIMARY KEY,
		workflow_version_id TEXT NOT NULL REFERENCES workflow_versions(id),
		execution_scope_id TEXT NOT NULL REFERENCES execution_scopes(id),
		network_topology_id TEXT NOT NULL REFERENCES network_topologies(id),
		status TEXT NOT NULL CHECK(status IN ('queued', 'running', 'completed', 'failed', 'cancelled')),
		algorithms TEXT NOT NULL DEFAULT '[]',
		progress REAL NOT NULL DEFAULT 0 CHECK(progress >= 0 AND progress <= 1),
		candidate_count INTEGER NOT NULL DEFAULT 0,
		selected_candidate_id TEXT,
		selected_plan_id TEXT REFERENCES schedule_plans(id),
		deadline_seconds REAL NOT NULL DEFAULT 0,
		budget REAL NOT NULL DEFAULT 0,
		configuration TEXT NOT NULL DEFAULT '{}',
		failure_reason TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		started_at DATETIME,
		completed_at DATETIME
	);
CREATE TABLE planning_algorithm_runs (
		id TEXT PRIMARY KEY,
		planning_session_id TEXT NOT NULL REFERENCES planning_sessions(id) ON DELETE CASCADE,
		algorithm TEXT NOT NULL,
		objective TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL CHECK(status IN ('queued', 'running', 'completed', 'failed', 'cancelled')),
		progress REAL NOT NULL DEFAULT 0 CHECK(progress >= 0 AND progress <= 1),
		candidate_count INTEGER NOT NULL DEFAULT 0,
		configuration TEXT NOT NULL DEFAULT '{}',
		failure_reason TEXT NOT NULL DEFAULT '',
		started_at DATETIME,
		completed_at DATETIME,
		UNIQUE(planning_session_id, algorithm)
	);
CREATE TABLE planning_candidates (
		id TEXT PRIMARY KEY,
		planning_session_id TEXT NOT NULL REFERENCES planning_sessions(id) ON DELETE CASCADE,
		algorithm_run_id TEXT NOT NULL REFERENCES planning_algorithm_runs(id) ON DELETE CASCADE,
		algorithm TEXT NOT NULL,
		objective TEXT NOT NULL DEFAULT '',
		rank INTEGER NOT NULL DEFAULT 0,
		pareto_optimal INTEGER NOT NULL DEFAULT 0,
		dominated INTEGER NOT NULL DEFAULT 0,
		feasible INTEGER NOT NULL DEFAULT 0,
		predicted_makespan_seconds REAL NOT NULL DEFAULT 0,
		predicted_cost REAL NOT NULL DEFAULT 0,
		plan TEXT NOT NULL,
		fingerprint TEXT NOT NULL,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(planning_session_id, fingerprint)
	);
CREATE INDEX idx_planning_candidates_session_rank ON planning_candidates(planning_session_id, rank);
CREATE INDEX idx_planning_candidates_session_pareto ON planning_candidates(planning_session_id, pareto_optimal, dominated);
CREATE TABLE execution_runs (
		id TEXT PRIMARY KEY,
		schedule_plan_id TEXT NOT NULL REFERENCES schedule_plans(id),
		mode TEXT NOT NULL CHECK(mode IN ('real', 'simulation', 'interactive')),
		seed INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'created',
		environment_snapshot_id TEXT NOT NULL DEFAULT '',
		started_at DATETIME,
		finished_at DATETIME,
		makespan_seconds REAL NOT NULL DEFAULT 0,
		cost REAL NOT NULL DEFAULT 0,
		failure_reason TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
CREATE INDEX execution_runs_started_idx ON execution_runs(started_at DESC, id DESC);
CREATE INDEX execution_runs_plan_idx ON execution_runs(schedule_plan_id);
CREATE INDEX schedule_plans_workflow_idx ON schedule_plans(workflow_version_id);
CREATE INDEX schedule_plan_assignments_plan_idx ON schedule_plan_assignments(schedule_plan_id);
CREATE INDEX activity_definitions_workflow_idx ON activity_definitions(workflow_version_id);
CREATE TABLE task_executions (
		id TEXT PRIMARY KEY,
		execution_run_id TEXT NOT NULL REFERENCES execution_runs(id),
		plan_assignment_id TEXT NOT NULL REFERENCES schedule_plan_assignments(id),
		activity_id TEXT NOT NULL REFERENCES activity_definitions(id),
		planned_resource_id TEXT NOT NULL REFERENCES resources(id),
		allocated_resource_id TEXT REFERENCES resources(id),
		attempt INTEGER NOT NULL DEFAULT 1,
		status TEXT NOT NULL DEFAULT 'blocked',
		ready_at REAL NOT NULL DEFAULT 0,
		data_ready_at REAL NOT NULL DEFAULT 0,
		queued_at REAL NOT NULL DEFAULT 0,
		started_at REAL NOT NULL DEFAULT 0,
		finished_at REAL NOT NULL DEFAULT 0,
		runtime_seconds REAL NOT NULL DEFAULT 0,
	queue_seconds REAL NOT NULL DEFAULT 0,
	transfer_seconds REAL NOT NULL DEFAULT 0,
	transfer_bytes INTEGER NOT NULL DEFAULT 0,
	interference_seconds REAL NOT NULL DEFAULT 0,
		overhead_seconds REAL NOT NULL DEFAULT 0,
		cost REAL NOT NULL DEFAULT 0,
		failure_reason TEXT NOT NULL DEFAULT '',
		metadata TEXT NOT NULL DEFAULT '{}',
		UNIQUE(execution_run_id, activity_id, attempt)
	);
CREATE TABLE activity_lifecycle_events (
		id TEXT PRIMARY KEY,
		task_execution_id TEXT NOT NULL REFERENCES task_executions(id),
		phase TEXT NOT NULL,
		status TEXT NOT NULL,
		started_at REAL NOT NULL DEFAULT 0,
		finished_at REAL NOT NULL DEFAULT 0,
		duration_seconds REAL NOT NULL DEFAULT 0,
		source TEXT NOT NULL CHECK(source IN ('measured', 'simulated')),
		error TEXT NOT NULL DEFAULT '',
		metadata TEXT NOT NULL DEFAULT '{}'
	);
CREATE TABLE activity_handles (
		id TEXT PRIMARY KEY,
		execution_run_id TEXT NOT NULL REFERENCES execution_runs(id),
		activity_id TEXT NOT NULL REFERENCES activity_definitions(id),
		resource_id TEXT NOT NULL REFERENCES resources(id),
		runtime_id TEXT NOT NULL,
		external_id TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL CHECK(status IN ('starting', 'running', 'completed', 'failed', 'stopped')),
		endpoints TEXT NOT NULL DEFAULT '[]',
		started_at REAL NOT NULL DEFAULT 0,
		finished_at REAL NOT NULL DEFAULT 0,
		exit_code INTEGER,
	failure TEXT NOT NULL DEFAULT '',
	log TEXT NOT NULL DEFAULT '',
	artifacts TEXT NOT NULL DEFAULT 'null',
		metadata TEXT NOT NULL DEFAULT '{}',
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
CREATE INDEX activity_handles_run_idx ON activity_handles(execution_run_id, activity_id);
CREATE TABLE data_objects (
	id TEXT PRIMARY KEY,
	workflow_version_id TEXT REFERENCES workflow_versions(id),
		producer_activity_id TEXT REFERENCES activity_definitions(id),
		logical_name TEXT NOT NULL,
		relative_path TEXT NOT NULL DEFAULT '',
		declared INTEGER NOT NULL DEFAULT 0,
		metadata TEXT NOT NULL DEFAULT '{}'
	);
CREATE TABLE data_object_instances (
		id TEXT PRIMARY KEY,
		data_object_id TEXT NOT NULL REFERENCES data_objects(id),
	execution_run_id TEXT REFERENCES execution_runs(id),
	producer_activity_id TEXT REFERENCES activity_definitions(id),
		attempt INTEGER NOT NULL DEFAULT 1,
		relative_path TEXT NOT NULL,
		size_bytes INTEGER NOT NULL DEFAULT 0 CHECK(size_bytes >= 0),
		checksum TEXT NOT NULL DEFAULT '',
		media_type TEXT NOT NULL DEFAULT '',
		discovered INTEGER NOT NULL DEFAULT 1,
		metadata TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(execution_run_id, producer_activity_id, attempt, relative_path)
	);
CREATE INDEX data_object_instances_created_idx ON data_object_instances(created_at DESC, id DESC);
CREATE TABLE storage_resources (
		id TEXT PRIMARY KEY,
		environment_version_id TEXT NOT NULL REFERENCES environment_versions(id),
		name TEXT NOT NULL,
	type TEXT NOT NULL CHECK(type IN ('local', 'pvc', 'nfs', 's3', 'lustre', 'gcs', 's3-compatible', 'ssh-filesystem')),
		endpoint TEXT NOT NULL DEFAULT '',
		capacity_bytes INTEGER NOT NULL DEFAULT 0 CHECK(capacity_bytes >= 0),
		shared INTEGER NOT NULL DEFAULT 0,
		read_only INTEGER NOT NULL DEFAULT 0,
		configuration TEXT NOT NULL DEFAULT '{}',
		credential_reference TEXT NOT NULL DEFAULT '',
		metadata TEXT NOT NULL DEFAULT '{}',
		UNIQUE(environment_version_id, name),
		UNIQUE(id, environment_version_id)
	);
CREATE TABLE storage_runtime_bindings (
		storage_resource_id TEXT NOT NULL REFERENCES storage_resources(id) ON DELETE CASCADE,
		environment_version_id TEXT NOT NULL REFERENCES environment_versions(id) ON DELETE CASCADE,
		runtime_id TEXT NOT NULL REFERENCES environment_runtimes(id) ON DELETE CASCADE,
		is_default INTEGER NOT NULL DEFAULT 0,
		host_path TEXT NOT NULL DEFAULT '',
		container_path TEXT NOT NULL DEFAULT '/akoflow/data',
		read_only INTEGER NOT NULL DEFAULT 0,
		configuration TEXT NOT NULL DEFAULT '{}',
		PRIMARY KEY(storage_resource_id, runtime_id),
		FOREIGN KEY(storage_resource_id, environment_version_id) REFERENCES storage_resources(id, environment_version_id),
		FOREIGN KEY(runtime_id, environment_version_id) REFERENCES environment_runtimes(id, environment_version_id)
	);
CREATE UNIQUE INDEX one_default_storage_per_runtime
	ON storage_runtime_bindings(environment_version_id, runtime_id)
	WHERE is_default = 1;
CREATE TABLE data_locations (
		id TEXT PRIMARY KEY,
		data_object_instance_id TEXT NOT NULL REFERENCES data_object_instances(id),
		storage_resource_id TEXT REFERENCES storage_resources(id),
		resource_id TEXT REFERENCES resources(id),
	execution_run_id TEXT REFERENCES execution_runs(id),
		uri TEXT NOT NULL,
		available_at REAL NOT NULL DEFAULT 0,
		verified_at REAL NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'ephemeral'
			CHECK(status IN ('ephemeral', 'staging', 'available', 'failed', 'deleted')),
		metadata TEXT NOT NULL DEFAULT '{}',
		UNIQUE(data_object_instance_id, uri)
	);
CREATE INDEX data_locations_object_idx ON data_locations(data_object_instance_id);
CREATE TABLE data_transfer_observations (
		id TEXT PRIMARY KEY,
		execution_run_id TEXT NOT NULL REFERENCES execution_runs(id),
		data_object_id TEXT REFERENCES data_objects(id),
		data_object_instance_id TEXT REFERENCES data_object_instances(id),
		producer_activity_id TEXT REFERENCES activity_definitions(id),
		consumer_activity_id TEXT REFERENCES activity_definitions(id),
		source_resource_id TEXT NOT NULL REFERENCES resources(id),
		target_resource_id TEXT NOT NULL REFERENCES resources(id),
		bytes INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL,
		started_at REAL NOT NULL DEFAULT 0,
		finished_at REAL NOT NULL DEFAULT 0,
		duration_seconds REAL NOT NULL DEFAULT 0,
		cost REAL NOT NULL DEFAULT 0,
		metadata TEXT NOT NULL DEFAULT '{}'
	);
CREATE INDEX data_transfer_observations_run_idx ON data_transfer_observations(execution_run_id);
CREATE TABLE queue_jobs (
		id TEXT PRIMARY KEY,
		category TEXT NOT NULL,
		event_type TEXT NOT NULL,
		aggregate_type TEXT NOT NULL DEFAULT '',
		aggregate_id TEXT NOT NULL DEFAULT '',
		payload BLOB NOT NULL DEFAULT X'',
		status TEXT NOT NULL DEFAULT 'pending'
			CHECK(status IN ('pending', 'leased', 'completed', 'failed', 'cancelled')),
		priority INTEGER NOT NULL DEFAULT 0,
		available_at DATETIME NOT NULL,
		lease_owner TEXT NOT NULL DEFAULT '',
		lease_expires_at DATETIME,
		attempts INTEGER NOT NULL DEFAULT 0,
		max_attempts INTEGER NOT NULL DEFAULT 5 CHECK(max_attempts > 0),
		idempotency_key TEXT,
		last_error TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		started_at DATETIME,
		completed_at DATETIME
	);
CREATE UNIQUE INDEX queue_jobs_idempotency_idx
		ON queue_jobs(idempotency_key) WHERE idempotency_key IS NOT NULL AND idempotency_key <> '';
CREATE INDEX queue_jobs_available_idx
		ON queue_jobs(status, category, available_at, priority DESC);
CREATE TABLE domain_events (
		id TEXT PRIMARY KEY,
		event_type TEXT NOT NULL,
		aggregate_type TEXT NOT NULL,
		aggregate_id TEXT NOT NULL,
		payload BLOB NOT NULL DEFAULT X'',
		occurred_at DATETIME NOT NULL,
		metadata TEXT NOT NULL DEFAULT '{}'
	);
CREATE INDEX domain_events_aggregate_idx
		ON domain_events(aggregate_type, aggregate_id, occurred_at);
CREATE INDEX domain_events_type_idx
		ON domain_events(event_type, occurred_at);
CREATE TABLE machine_configurations (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	ownership TEXT NOT NULL DEFAULT 'user' CHECK(ownership IN ('system', 'user')),
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE machine_configuration_versions (
	id TEXT PRIMARY KEY,
	machine_configuration_id TEXT NOT NULL REFERENCES machine_configurations(id) ON DELETE CASCADE,
	version INTEGER NOT NULL CHECK(version > 0),
	status TEXT NOT NULL CHECK(status IN ('draft', 'published', 'deprecated')),
	playbook_yaml TEXT NOT NULL,
	content_sha256 TEXT NOT NULL,
	compatibility TEXT NOT NULL DEFAULT '{}',
	variables_schema TEXT NOT NULL DEFAULT '{}',
	validation_checks TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(machine_configuration_id, version)
);
CREATE TABLE cloud_capacity_targets (
	id TEXT PRIMARY KEY,
	environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	provider TEXT NOT NULL CHECK(provider IN ('gcp', 'aws', 'azure')),
	provider_machine_type TEXT NOT NULL,
	region TEXT NOT NULL,
	zone_policy TEXT NOT NULL DEFAULT 'any-compatible',
	fixed_zone TEXT NOT NULL DEFAULT '',
	image_reference TEXT NOT NULL,
	architecture TEXT NOT NULL DEFAULT 'amd64',
	vcpu INTEGER NOT NULL CHECK(vcpu > 0),
	memory_mib INTEGER NOT NULL CHECK(memory_mib > 0),
	provisioning_mode TEXT NOT NULL DEFAULT 'standard' CHECK(provisioning_mode IN ('standard', 'spot')),
	maximum_instances INTEGER NOT NULL DEFAULT 1 CHECK(maximum_instances > 0),
	lifecycle_policy TEXT NOT NULL DEFAULT 'destroy-after-execution',
	configuration TEXT NOT NULL DEFAULT '{}',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(environment_id, name)
);
CREATE TABLE cloud_capacity_target_configurations (
	capacity_target_id TEXT NOT NULL REFERENCES cloud_capacity_targets(id) ON DELETE CASCADE,
	configuration_version_id TEXT NOT NULL REFERENCES machine_configuration_versions(id),
	execution_order INTEGER NOT NULL CHECK(execution_order >= 0),
	variables TEXT NOT NULL DEFAULT '{}',
	required INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	PRIMARY KEY(capacity_target_id, configuration_version_id),
	UNIQUE(capacity_target_id, execution_order)
);
CREATE INDEX cloud_capacity_targets_environment_idx ON cloud_capacity_targets(environment_id, enabled);
CREATE TABLE cloud_provisioned_instances (
	id TEXT PRIMARY KEY,
	capacity_target_id TEXT NOT NULL REFERENCES cloud_capacity_targets(id),
	environment_id TEXT NOT NULL REFERENCES environments(id),
	provider TEXT NOT NULL,
	provider_id TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	status TEXT NOT NULL CHECK(status IN ('provisioning','configuring','ready','stopped','destroying','destroyed','failed')),
	public_address TEXT NOT NULL DEFAULT '',
	private_address TEXT NOT NULL DEFAULT '',
	ssh_username TEXT NOT NULL DEFAULT '',
	ssh_credential_ref TEXT NOT NULL DEFAULT '',
	disk TEXT NOT NULL DEFAULT '{}',
	terraform_output TEXT NOT NULL DEFAULT '{}',
	failure_reason TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	ready_at DATETIME,
	destroyed_at DATETIME
);
CREATE INDEX cloud_instances_environment_status_idx ON cloud_provisioned_instances(environment_id, status);
CREATE TABLE cloud_operation_runs (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL CHECK(kind IN ('provision','configure','validate','start','stop','destroy','attach-volume','detach-volume')),
	status TEXT NOT NULL CHECK(status IN ('queued','running','completed','failed','cancelled')),
	environment_id TEXT NOT NULL REFERENCES environments(id),
	capacity_target_id TEXT NOT NULL DEFAULT '',
	instance_id TEXT NOT NULL DEFAULT '',
	execution_run_id TEXT NOT NULL DEFAULT '',
	activity_id TEXT NOT NULL DEFAULT '',
	phase TEXT NOT NULL DEFAULT 'queued',
	request TEXT NOT NULL DEFAULT '{}',
	failure_reason TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	started_at DATETIME,
	finished_at DATETIME
);
CREATE INDEX cloud_operation_runs_created_idx ON cloud_operation_runs(created_at DESC);
CREATE INDEX cloud_operations_instance_idx ON cloud_operation_runs(instance_id,created_at DESC,id DESC);
CREATE INDEX cloud_operations_environment_idx ON cloud_operation_runs(environment_id,created_at DESC,id DESC);
CREATE INDEX cloud_operations_target_idx ON cloud_operation_runs(capacity_target_id,created_at DESC,id DESC);
CREATE INDEX cloud_operations_execution_idx ON cloud_operation_runs(execution_run_id,created_at DESC,id DESC);
CREATE TABLE cloud_operation_events (
	operation_id TEXT NOT NULL REFERENCES cloud_operation_runs(id) ON DELETE CASCADE,
	sequence INTEGER NOT NULL,
	timestamp DATETIME NOT NULL,
	tool TEXT NOT NULL DEFAULT '', phase TEXT NOT NULL DEFAULT '', level TEXT NOT NULL DEFAULT 'info',
	event TEXT NOT NULL, task TEXT NOT NULL DEFAULT '', host TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL DEFAULT '', raw TEXT NOT NULL DEFAULT '', duration_seconds REAL NOT NULL DEFAULT 0,
	PRIMARY KEY(operation_id, sequence)
);
CREATE TABLE cloud_catalog_snapshots (
    environment_id TEXT PRIMARY KEY REFERENCES environments(id) ON DELETE CASCADE,
    catalog TEXT NOT NULL,
    discovered_at DATETIME NOT NULL
);

CREATE TABLE schema_metadata (
	checksum TEXT NOT NULL,
	applied_at DATETIME NOT NULL
);
CREATE TABLE storage_download_runs (
	id TEXT PRIMARY KEY,
	storage_resource_id TEXT NOT NULL REFERENCES storage_resources(id) ON DELETE CASCADE,
	path TEXT NOT NULL,
	status TEXT NOT NULL CHECK(status IN ('queued','ready','streaming','completed','failed')),
	strategy TEXT NOT NULL DEFAULT 'stream',
	url TEXT NOT NULL DEFAULT '', size_bytes INTEGER NOT NULL DEFAULT 0,
	transferred_bytes INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
);
CREATE TABLE storage_index_runs (
	id TEXT PRIMARY KEY, storage_resource_id TEXT NOT NULL REFERENCES storage_resources(id) ON DELETE CASCADE,
	status TEXT NOT NULL, indexed_entries INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL, finished_at DATETIME
);
CREATE TABLE environment_connection_checks (
		id TEXT PRIMARY KEY,
		connection_id TEXT NOT NULL REFERENCES environment_connections(id) ON DELETE CASCADE,
		status TEXT NOT NULL CHECK(status IN ('online', 'offline')),
		message TEXT NOT NULL DEFAULT '',
		latency_ms REAL NOT NULL DEFAULT 0,
		checked_at DATETIME NOT NULL,
		metadata TEXT NOT NULL DEFAULT '{}'
	);
CREATE INDEX environment_connection_checks_history_idx
	ON environment_connection_checks(connection_id, checked_at DESC);

CREATE TABLE simulation_engines (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	driver TEXT NOT NULL UNIQUE,
	enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE simulation_scenarios (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	environment_version_id TEXT NOT NULL REFERENCES environment_versions(id),
	environment_snapshot_id TEXT NOT NULL DEFAULT '',
	engine_id TEXT NOT NULL REFERENCES simulation_engines(id),
	seed INTEGER NOT NULL DEFAULT 0,
	network_overrides TEXT NOT NULL DEFAULT '{}',
	interference_model TEXT NOT NULL DEFAULT '{}',
	cost_model TEXT NOT NULL DEFAULT '{}',
	data_scale REAL NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE simulation_runs (
	id TEXT PRIMARY KEY,
	scenario_id TEXT NOT NULL REFERENCES simulation_scenarios(id),
	execution_run_id TEXT NOT NULL UNIQUE REFERENCES execution_runs(id),
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE audit_events (
 request_id TEXT NOT NULL DEFAULT '',
 correlation_id TEXT NOT NULL DEFAULT '',
 transport TEXT NOT NULL DEFAULT '',
 source TEXT NOT NULL DEFAULT '',
 method TEXT NOT NULL DEFAULT '',
 route TEXT NOT NULL DEFAULT '',
 status INTEGER NOT NULL DEFAULT 0,
 duration_ms INTEGER NOT NULL DEFAULT 0,
 auth_outcome TEXT NOT NULL DEFAULT '',
 activity_id TEXT NOT NULL DEFAULT '',
 attempt INTEGER NOT NULL DEFAULT 0,
 operation_id TEXT NOT NULL DEFAULT '',

	id TEXT PRIMARY KEY,
	event_type TEXT NOT NULL,
	actor_id TEXT NOT NULL DEFAULT '',
	actor_type TEXT NOT NULL DEFAULT '',
	environment_id TEXT NOT NULL DEFAULT '',
	resource_id TEXT NOT NULL DEFAULT '',
	connection_id TEXT NOT NULL DEFAULT '',
	runtime_id TEXT NOT NULL DEFAULT '',
	session_id TEXT NOT NULL DEFAULT '',
	execution_id TEXT NOT NULL DEFAULT '',
	external_id TEXT NOT NULL DEFAULT '',
	outcome TEXT NOT NULL CHECK(outcome IN ('started', 'succeeded', 'failed')),
	summary TEXT NOT NULL,
	metadata TEXT NOT NULL DEFAULT '{}',
	occurred_at DATETIME NOT NULL
);
CREATE INDEX audit_events_time_idx ON audit_events(occurred_at DESC);
CREATE INDEX audit_events_resource_idx ON audit_events(resource_id, occurred_at DESC);
CREATE INDEX audit_events_environment_idx ON audit_events(environment_id, occurred_at DESC);
CREATE INDEX audit_events_connection_idx ON audit_events(connection_id, occurred_at DESC);
CREATE TABLE console_commands (
	id TEXT PRIMARY KEY,
	resource_id TEXT NOT NULL REFERENCES resources(id),
	runtime_id TEXT NOT NULL,
	connection_id TEXT NOT NULL,
	actor_id TEXT NOT NULL DEFAULT '',
	command_text TEXT NOT NULL,
	working_directory TEXT NOT NULL DEFAULT '',
	environment TEXT NOT NULL DEFAULT '{}',
	cpu_cores INTEGER NOT NULL DEFAULT 0,
	memory_bytes INTEGER NOT NULL DEFAULT 0,
	timeout_seconds INTEGER NOT NULL,
	status TEXT NOT NULL CHECK(status IN ('running','completed','failed')),
	stdout TEXT NOT NULL DEFAULT '',
	stderr TEXT NOT NULL DEFAULT '',
	exit_code INTEGER,
	external_id TEXT NOT NULL DEFAULT '',
	failure TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	started_at DATETIME NOT NULL,
	finished_at DATETIME
);
CREATE INDEX console_commands_created_idx ON console_commands(created_at DESC);
CREATE INDEX console_commands_feed_idx ON console_commands(started_at DESC, id DESC, status);
CREATE INDEX console_commands_resource_idx ON console_commands(resource_id, created_at DESC);

CREATE TABLE console_sessions (
    id TEXT PRIMARY KEY,
    resource_id TEXT NOT NULL REFERENCES resources(id),
    runtime_id TEXT NOT NULL,
    connection_id TEXT NOT NULL,
    actor_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK(status IN ('starting','connected','closed','failed')),
    external_id TEXT NOT NULL DEFAULT '',
    failure TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL,
    connected_at DATETIME,
    finished_at DATETIME
);
CREATE INDEX console_sessions_created_idx ON console_sessions(created_at DESC);
CREATE INDEX console_sessions_feed_idx ON console_sessions(COALESCE(connected_at, created_at) DESC, id DESC, status);

CREATE TABLE console_session_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT NOT NULL,
    direction TEXT NOT NULL CHECK(direction IN ('input','output')),
    payload BLOB NOT NULL,
    occurred_at DATETIME NOT NULL
);
CREATE INDEX console_session_logs_session_idx ON console_session_logs(session_id, id);

-- Content-addressed executable/data plane. URI credentials are kept in
-- connector bindings, never in location records.
CREATE TABLE artifact_versions (
    id TEXT PRIMARY KEY, artifact_id TEXT NOT NULL, name TEXT NOT NULL, version TEXT NOT NULL,
    scope TEXT NOT NULL, scope_id TEXT NOT NULL DEFAULT '',
    UNIQUE(artifact_id, version, scope, scope_id)
);
CREATE TABLE artifact_variants (
    id TEXT PRIMARY KEY, artifact_version_id TEXT NOT NULL REFERENCES artifact_versions(id) ON DELETE CASCADE,
    digest TEXT NOT NULL CHECK(digest GLOB 'sha256:[0-9a-fA-F]*' AND length(digest) = 71), format TEXT NOT NULL, architecture TEXT NOT NULL DEFAULT '', size_bytes INTEGER NOT NULL DEFAULT 0 CHECK(size_bytes >= 0),
    UNIQUE(artifact_version_id, digest)
);
CREATE TABLE transfer_endpoints (
    id TEXT PRIMARY KEY, kind TEXT NOT NULL, uri TEXT NOT NULL, resource_id TEXT REFERENCES resources(id) ON DELETE CASCADE,
    environment_id TEXT REFERENCES environments(id) ON DELETE CASCADE, configuration TEXT NOT NULL DEFAULT '{}'
);
CREATE TABLE connector_bindings (
    id TEXT PRIMARY KEY, endpoint_id TEXT NOT NULL REFERENCES transfer_endpoints(id) ON DELETE CASCADE,
    connector TEXT NOT NULL, credential_ref TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE artifact_locations (
    id TEXT PRIMARY KEY, variant_id TEXT NOT NULL REFERENCES artifact_variants(id) ON DELETE CASCADE,
    endpoint_id TEXT NOT NULL REFERENCES transfer_endpoints(id) ON DELETE CASCADE, uri TEXT NOT NULL, digest TEXT NOT NULL CHECK(digest GLOB 'sha256:[0-9a-fA-F]*' AND length(digest) = 71),
    scope TEXT NOT NULL, scope_id TEXT NOT NULL DEFAULT '', available INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE artifact_materializations (
    id TEXT PRIMARY KEY, run_id TEXT REFERENCES execution_runs(id) ON DELETE CASCADE, activity_id TEXT REFERENCES activity_definitions(id) ON DELETE CASCADE,
    variant_id TEXT NOT NULL REFERENCES artifact_variants(id) ON DELETE RESTRICT, digest TEXT NOT NULL CHECK(digest GLOB 'sha256:[0-9a-fA-F]*' AND length(digest) = 71), resource_id TEXT NOT NULL REFERENCES resources(id) ON DELETE CASCADE,
	environment_version_id TEXT REFERENCES environment_versions(id) ON DELETE CASCADE, destination_path TEXT NOT NULL, status TEXT NOT NULL,
    verified_digest TEXT NOT NULL DEFAULT '', updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE transfer_runs (
    id TEXT PRIMARY KEY, plan_id TEXT NOT NULL, execution_run_id TEXT NOT NULL DEFAULT '',
    activity_id TEXT NOT NULL DEFAULT '', strategy TEXT NOT NULL, status TEXT NOT NULL,
    verified_blobs TEXT NOT NULL DEFAULT '[]', completed_chunks TEXT NOT NULL DEFAULT '[]',
    started_at REAL NOT NULL DEFAULT 0, finished_at REAL NOT NULL DEFAULT 0,
    transferred_bytes INTEGER NOT NULL DEFAULT 0, logical_bytes INTEGER NOT NULL DEFAULT 0,
    network_bytes INTEGER NOT NULL DEFAULT 0, route TEXT NOT NULL DEFAULT '{}', error TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE transfer_chunk_runs (
    transfer_run_id TEXT NOT NULL REFERENCES transfer_runs(id) ON DELETE CASCADE,
    chunk_index INTEGER NOT NULL, offset_bytes INTEGER NOT NULL, size_bytes INTEGER NOT NULL,
    digest TEXT NOT NULL DEFAULT '', status TEXT NOT NULL CHECK(status IN ('planned','running','completed','failed')),
    attempts INTEGER NOT NULL DEFAULT 0, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY(transfer_run_id, chunk_index)
);
CREATE TABLE workflow_operation_events (
    id TEXT PRIMARY KEY,
    execution_run_id TEXT NOT NULL REFERENCES execution_runs(id) ON DELETE CASCADE,
    activity_id TEXT NOT NULL DEFAULT '', operation_id TEXT NOT NULL,
    parent_operation_id TEXT NOT NULL DEFAULT '', transfer_run_id TEXT NOT NULL DEFAULT '',
    command_id TEXT NOT NULL DEFAULT '', sequence INTEGER NOT NULL,
    level TEXT NOT NULL CHECK(level IN ('debug','info','warning','error')),
    category TEXT NOT NULL, phase TEXT NOT NULL,
    message TEXT NOT NULL, command_sanitized TEXT NOT NULL DEFAULT '',
    progress_bytes INTEGER NOT NULL DEFAULT 0, total_bytes INTEGER NOT NULL DEFAULT 0,
    throughput_bps REAL NOT NULL DEFAULT 0, exit_code INTEGER,
    stdout_excerpt TEXT NOT NULL DEFAULT '', stderr_excerpt TEXT NOT NULL DEFAULT '',
    metadata TEXT NOT NULL DEFAULT '{}', occurred_at DATETIME NOT NULL,
    UNIQUE(operation_id, sequence)
);
CREATE INDEX workflow_operation_events_run_idx ON workflow_operation_events(execution_run_id, occurred_at, sequence);
CREATE INDEX workflow_operation_events_activity_idx ON workflow_operation_events(execution_run_id, activity_id, occurred_at);
CREATE INDEX workflow_operation_events_operation_idx ON workflow_operation_events(operation_id, sequence);
CREATE TABLE activity_workspaces (
    id TEXT PRIMARY KEY,
    execution_run_id TEXT NOT NULL REFERENCES execution_runs(id) ON DELETE CASCADE,
    activity_id TEXT NOT NULL,
    environment_id TEXT NOT NULL DEFAULT '',
    resource_id TEXT NOT NULL,
    runtime_id TEXT NOT NULL,
    connection_id TEXT NOT NULL DEFAULT '',
    uri TEXT NOT NULL,
    execution_path TEXT NOT NULL,
    observation_path TEXT NOT NULL,
    driver TEXT NOT NULL,
    state TEXT NOT NULL CHECK(state IN ('planned','active','sealed','releasable','releasing','released','failed')),
    retention TEXT NOT NULL CHECK(retention IN ('intermediate','final','pinned')),
    is_final INTEGER NOT NULL DEFAULT 0,
    pinned INTEGER NOT NULL DEFAULT 0,
    manifest TEXT NOT NULL DEFAULT '{}',
    file_count INTEGER NOT NULL DEFAULT 0,
    size_bytes INTEGER NOT NULL DEFAULT 0,
    input_bytes INTEGER NOT NULL DEFAULT 0,
    output_bytes INTEGER NOT NULL DEFAULT 0,
    reclaimed_bytes INTEGER NOT NULL DEFAULT 0,
    release_reason TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL,
    sealed_at DATETIME,
    released_at DATETIME,
    UNIQUE(execution_run_id, activity_id)
);
CREATE INDEX activity_workspaces_run_idx ON activity_workspaces(execution_run_id, activity_id);
CREATE INDEX activity_workspaces_state_idx ON activity_workspaces(state, created_at);
CREATE TABLE workspace_leases (
    id TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL REFERENCES activity_workspaces(id) ON DELETE CASCADE,
    execution_run_id TEXT NOT NULL REFERENCES execution_runs(id) ON DELETE CASCADE,
    producer_activity_id TEXT NOT NULL,
    consumer_activity_id TEXT NOT NULL,
    released INTEGER NOT NULL DEFAULT 0,
    released_at DATETIME,
    release_reason TEXT NOT NULL DEFAULT '',
    UNIQUE(execution_run_id, producer_activity_id, consumer_activity_id)
);
CREATE INDEX workspace_leases_workspace_idx ON workspace_leases(workspace_id, released);
CREATE TABLE planned_lifecycle_actions (
    id TEXT PRIMARY KEY, schedule_plan_id TEXT NOT NULL REFERENCES schedule_plans(id) ON DELETE CASCADE,
    capacity_target_id TEXT NOT NULL, cloud_instance_id TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL CHECK(action IN ('provision','configure','validate','start','stop','destroy','attach-volume','detach-volume')),
    earliest_start REAL NOT NULL DEFAULT 0, expected_duration REAL NOT NULL DEFAULT 0,
    depends_on TEXT NOT NULL DEFAULT '[]', metadata TEXT NOT NULL DEFAULT '{}'
);
CREATE TABLE artifact_builds (
    id TEXT PRIMARY KEY,
    artifact_version_id TEXT NOT NULL REFERENCES artifact_versions(id) ON DELETE CASCADE,
    source_type TEXT NOT NULL,
    context_digest TEXT NOT NULL CHECK(context_digest GLOB 'sha256:[0-9a-fA-F]*' AND length(context_digest) = 71),
    recipe_path TEXT NOT NULL DEFAULT '',
    recipe_digest TEXT NOT NULL CHECK(recipe_digest GLOB 'sha256:[0-9a-fA-F]*' AND length(recipe_digest) = 71),
    target_format TEXT NOT NULL,
    target_os TEXT NOT NULL DEFAULT 'linux',
    target_architecture TEXT NOT NULL,
    build_arguments TEXT NOT NULL DEFAULT '{}',
    cache_key TEXT NOT NULL UNIQUE,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE build_contexts (
    digest TEXT PRIMARY KEY CHECK(digest GLOB 'sha256:[0-9a-fA-F]*' AND length(digest) = 71),
    storage_uri TEXT NOT NULL,
    size_bytes INTEGER NOT NULL DEFAULT 0 CHECK(size_bytes >= 0),
    media_type TEXT NOT NULL DEFAULT 'application/vnd.akoflow.build-context.v1+tar',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE build_runs (
    id TEXT PRIMARY KEY,
    artifact_build_id TEXT NOT NULL REFERENCES artifact_builds(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK(status IN ('queued','preparing','building','verifying','publishing','completed','failed','cancelled')),
    output_variant_id TEXT REFERENCES artifact_variants(id) ON DELETE RESTRICT,
    output_digest TEXT NOT NULL DEFAULT '' CHECK(output_digest = '' OR (output_digest GLOB 'sha256:[0-9a-fA-F]*' AND length(output_digest) = 71)),
    logs TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    started_at DATETIME,
    finished_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX build_runs_build_idx ON build_runs(artifact_build_id, created_at DESC);
CREATE TABLE activity_metric_samples (
    execution_run_id TEXT NOT NULL,
    activity_id TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    observed_at REAL NOT NULL,
    cpu_seconds REAL NOT NULL,
    memory_bytes INTEGER NOT NULL,
    read_bytes INTEGER NOT NULL,
    write_bytes INTEGER NOT NULL,
    source TEXT NOT NULL,
    scope TEXT NOT NULL,
    PRIMARY KEY (execution_run_id, activity_id, attempt, observed_at)
);
CREATE INDEX activity_metric_samples_run_idx
    ON activity_metric_samples(execution_run_id, activity_id, attempt);

CREATE INDEX audit_events_request_id_feed_idx ON audit_events(request_id, occurred_at DESC, id DESC);
CREATE INDEX audit_events_correlation_id_feed_idx ON audit_events(correlation_id, occurred_at DESC, id DESC);
CREATE INDEX audit_events_event_type_feed_idx ON audit_events(event_type, occurred_at DESC, id DESC);
CREATE INDEX audit_events_execution_id_feed_idx ON audit_events(execution_id, occurred_at DESC, id DESC);
CREATE INDEX audit_events_operation_id_feed_idx ON audit_events(operation_id, occurred_at DESC, id DESC);
CREATE INDEX audit_events_actor_id_feed_idx ON audit_events(actor_id, occurred_at DESC, id DESC);
CREATE INDEX audit_events_method_feed_idx ON audit_events(method, occurred_at DESC, id DESC);
CREATE INDEX audit_events_status_feed_idx ON audit_events(status, occurred_at DESC, id DESC);
CREATE INDEX audit_events_transport_feed_idx ON audit_events(transport, occurred_at DESC, id DESC);
CREATE INDEX audit_events_runtime_id_feed_idx ON audit_events(runtime_id, occurred_at DESC, id DESC);
CREATE INDEX audit_events_activity_id_feed_idx ON audit_events(activity_id, occurred_at DESC, id DESC);
CREATE INDEX audit_events_outcome_feed_idx ON audit_events(outcome, occurred_at DESC, id DESC);
CREATE INDEX audit_events_route_feed_idx ON audit_events(route, occurred_at DESC, id DESC);
CREATE INDEX audit_events_feed_idx ON audit_events(occurred_at DESC, id DESC);

CREATE TABLE audit_entity_context (
 entity_type TEXT NOT NULL,
 entity_id TEXT NOT NULL,
 provenance TEXT NOT NULL,
 PRIMARY KEY(entity_type, entity_id)
);

CREATE TABLE scheduler_plugin_sources (
    id TEXT PRIMARY KEY,
    payload TEXT NOT NULL,
    active_payload TEXT NOT NULL DEFAULT ''
);
CREATE TABLE scheduler_plugin_revisions (
    id TEXT NOT NULL,
    revision INTEGER NOT NULL,
    payload TEXT NOT NULL,
    PRIMARY KEY(id, revision)
);

-- Recurring execution schedules
CREATE TABLE execution_schedules (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    workflow_version_id TEXT NOT NULL REFERENCES workflow_versions(id),
    schedule_plan_id TEXT NOT NULL REFERENCES schedule_plans(id),
    frequency TEXT NOT NULL CHECK(frequency IN ('daily','weekly')),
    local_time TEXT NOT NULL,
    weekday INTEGER NOT NULL CHECK(weekday BETWEEN 0 AND 6),
    time_zone TEXT NOT NULL,
    missed_policy TEXT NOT NULL CHECK(missed_policy IN ('skip','latest')),
    overlap_policy TEXT NOT NULL CHECK(overlap_policy IN ('skip','allow')),
    paused INTEGER NOT NULL DEFAULT 0 CHECK(paused IN (0,1)),
    next_at INTEGER NOT NULL
);
CREATE INDEX execution_schedules_due_idx ON execution_schedules(next_at) WHERE paused=0;

CREATE TABLE execution_schedule_occurrences (
    schedule_id TEXT NOT NULL REFERENCES execution_schedules(id) ON DELETE CASCADE,
    scheduled_at INTEGER NOT NULL,
    handled_at INTEGER NOT NULL,
    outcome TEXT NOT NULL CHECK(outcome IN ('launched','missed','overlap','blocked')),
    run_id TEXT UNIQUE REFERENCES execution_runs(id),
    detail TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(schedule_id, scheduled_at),
    CHECK((outcome='launched') = (run_id IS NOT NULL))
);
CREATE INDEX execution_schedule_launches_idx ON execution_schedule_occurrences(schedule_id, scheduled_at DESC) WHERE run_id IS NOT NULL;

-- Durable activity gates
CREATE TABLE execution_gates (
    execution_run_id TEXT NOT NULL REFERENCES execution_runs(id) ON DELETE CASCADE,
    activity_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK(kind IN ('wait','approval','event','webhook','signal')),
    deadline_ns INTEGER NOT NULL,
    released_ns INTEGER,
    PRIMARY KEY(execution_run_id, activity_id)
);

-- Webhook fields
ALTER TABLE execution_gates ADD COLUMN fields_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE execution_gates ADD COLUMN payload_json TEXT;

-- Harness runs
CREATE TABLE harness_runs (
    id TEXT PRIMARY KEY,
    status TEXT NOT NULL,
    updated_ns INTEGER NOT NULL,
    document TEXT NOT NULL
);
CREATE INDEX harness_runs_updated ON harness_runs(updated_ns DESC);

-- Harness presets
CREATE TABLE harness_presets (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    name_key TEXT NOT NULL UNIQUE,
    revision INTEGER NOT NULL CHECK (revision > 0),
    created_ns INTEGER NOT NULL,
    updated_ns INTEGER NOT NULL,
    request_json TEXT NOT NULL
);
