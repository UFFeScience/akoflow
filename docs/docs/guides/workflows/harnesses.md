---
title: Build a workflow with a Harness
sidebar_label: Harnesses
description: Start with a goal and a list of permitted container images. Review each new activity as it appears on the workflow graph.
---

# Build a workflow with a Harness

A Harness can start on an empty graph. Give it a goal and allow the container images it can use. A connected model proposes activities, commands and dependencies as the workflow grows. One step can add several activities. AkôFlow saves a new version of the same workflow after each accepted decision. Open any completed workflow to edit, duplicate, export or run it independently.

Use a matching Desktop and daemon with Harness support. The daemon needs Docker with Linux containers on amd64 or arm64. It builds a small worker on first use with the local Go toolchain, included in the daemon image. Each Harness runs in its own read-only container with no network, Docker socket or host folders. The daemon handles model requests and submits ordinary workflow activities to the selected environment.

## Build from an empty graph

1. Open **Workflows → Definitions** and create a workflow. Select **Build with harness** on the empty diagram or type `agent` in the first-step search and press Enter. You can also open **Harnesses → New harness**.
2. Click an image such as `alpine:3.20` on the **Allowed containers** card or paste a list of image references, one per line. Select the images to permit and confirm the list. When editing an existing workflow you can also choose **Review images from draft**. The Harness only gets the images you allow. Use an image with a compatible shell. Pin a digest when the exact image matters.
3. Select the model on the toolbar to configure a provider. A connected Ollama model can be selected automatically. The **Built-in** option checks each permitted image with a simple script. Choose a model to interpret your goal.
4. Pick **One at a time** and enter a goal on the Harness node. For example, “Write 4, 6 and 8 on separate lines in numbers.txt. In the next activity, read every line, calculate the sum and report it with AKOFLOW_METRIC count. Finish after two activities.”
5. Start in **Compose only** with **Review each step** enabled. A dashed card shows the next proposal. Check the command, image and dependencies. Click **Approve step** to add it. Inspect the first saved version while the agent decides what to do next.
6. Select a step to replay that version or click an activity for its details. When the run finishes, select **Open workflow**. Inside the editor, **Use in editor** previews changes to your draft. Confirm **Add to workflow** to keep editing. You can undo that import before making further edits.

The Harness is a control node. The saved graph contains only native activities and their dependencies. A step can create independent branches, join previous outputs or repeat an activity. Each new version includes the preceding steps. Multiple Harnesses produce separate workflows.

The diagram grows from left to right. Repeated activities share one card. To inspect a particular copy, use **Find an activity** and search for its name, such as `trial-2`. In the workflow editor each copy has its own editable command and dependencies. **Adaptive** and **Parallel exploration** allow repeated copies within the activity budget when you start from containers. Use **Edit limits** to set a lower cap.

Select a card to open **Activity details** beside the graph. Hover or focus a name under **Depends on** or **Unlocks** to highlight its connections. Click the name to follow that activity. You can also select an arrow and choose either endpoint, or press **Escape** to dismiss the connection. **Review step** returns to the pending batch so you can check the other commands before approving it.

On **Harnesses**, the active cards show which agents are planning and which need review. Open a card to continue from its current step. Search the recent history by goal, activity name, image, model or status.

### Adjust a proposal

Check the command against the goal, even when the agent's explanation sounds correct. If a proposed command and image exactly match a completed step, the review panel links to the repeated command. Keep an intentional repeat, edit the command or ask the model to try again.

Use **Ask for changes** to tell the model what needs to change. For example, “Use the existing file and include the first line in the sum.” A revision replaces the pending proposal without saving a workflow version or running any command. The model sees the proposed code and your explicit comment. It does not receive edits you type in the command editor. Changing a filename manually may require an explicit reminder in the next step.

Review the returned proposal. If the model returns invalid revisions after three attempts, the previous commands remain pending with a warning. A model connection failure can stop the run. You can request up to three revisions for each pending step. Each request uses the remaining time and can incur model charges.

**Edit command** lets you correct a generated command directly. Check the final text before approving it. The activity history retains the original suggestion. If a previous step already achieved the goal, choose **Finish here** to discard the pending proposal and keep the completed workflow.

### Execute generated activities

Open the mode selector, choose **Real execution**, and select an execution environment. AkôFlow requires explicit review of each generated batch in this mode. Check the complete shell commands and their intended effects on files and external services. An image permission limits the image the model can choose. The programs in an approved activity run with the capabilities of its normal execution environment. Use an isolated environment suitable for the proposed work.

The default generated activity requests one CPU and 256 MiB of memory. Simulation uses a one-second placeholder per newly authored activity. This estimate cannot predict the actual runtime of an unknown program. Check the execution logs for measured output. In the sum example the expected value is 18.

## Reuse a predefined activity catalog

You can constrain the agent to existing commands through **Activity source → Reuse existing activities**. Select a source workflow, then toggle eligible cards on its graph. Selecting a card lets you inspect the original command and choose a required result. Return to **Start from containers** to build from scratch.

### Try the three-step example

1. Open **Workflows → Harnesses → New harness**.
2. Choose **Activity source → Reuse existing activities**. Select **Built-in demo · Alpine**, **Use demo goal**, **Adaptive** and **Built-in**. The built-in provider follows dependency order without a model account. It ignores the text of the goal.
3. Start in **Compose only**. Open each decision to see which part of the graph it added.
4. Open the resulting workflow. Use **Use settings** on the Harness run to start a separate experiment with the same configuration.

| Step | Activities added | Cumulative workflow | Evidence in real execution |
| --- | --- | --- | --- |
| 1 | `prepare` | v1 with 1 activity | A sample file and a count of 100 |
| 2 | `baseline`, `candidate` | v2 with 3 activities | Independent scores of 0.72 and 0.86 |
| 3 | `compare` | v3 with 4 activities | The higher score, 0.86 |

**Simulate** uses an environment with a simulation runtime. Times and costs are estimates. For executable-only activities the simulator can use the runtime predicted by the plan. Simulation does not run scripts or measure scores.

**Real execution** requires an execution runtime. Review the images and commands before starting. Each round uses native HEFT planning for the current graph and dispatches only newly added activities. AkôFlow verifies predecessor workspace manifests before reusing files across steps. Intermediate files are retained. The final plan also supports a fresh run of the complete graph.

## Review each addition to the DAG

Enable step review to inspect each proposed batch before it becomes part of the workflow. Check the reason, activities, images and dependency edges. Approving the second step of the example adds both `baseline` and `candidate` in the same version. The Harness waits for the result before proposing `compare`. Without step review, approved catalog activities are added automatically.

While waiting, the daemon records the proposal in the Harness history. It creates no new workflow version, plan or execution until approval. The time limit continues to run. Cancel to discard the proposal and retain earlier versions. A timeout or daemon restart also invalidates an outstanding proposal. Saving a preset preserves the review setting.

## Save a Harness for later

Enter a goal on the Harness card. To record evaluation criteria, open the model settings and add **Context**. Choose **Save as preset** and enter a unique name. Saving a preset creates no workflow, submits no tasks and makes no inference request. A preset stores provider and model IDs. The corresponding connection stays on the daemon.

Choose **Use preset** in the Harness list to review a fresh run. Check the catalog version, current model and environment before starting. Changes to a preset leave past decisions and workflows intact. If someone edits it while the canvas is open, reload before saving again.

## Make the next step depend on a result

Choose **Activity source → Reuse existing activities**, then **Built-in demo · Decide from a score**, a model, **One at a time** and **Real execution**. Keep the limits at two steps and two activities. Leave the required result empty so either outcome is allowed.

> First evaluate. Look at the score in the previous step. Select accept when score is at least 0.8. Otherwise select improve. Finish after exactly two activities.

The first activity prints the example value `AKOFLOW_METRIC score=0.72`. The expected second choice is `improve`. Run the same example with a threshold of 0.7 and the expected choice is `accept`. Inspect each decision and the actual activity logs. A model can make a wrong choice. Use a native [conditional operator](/docs/guides/workflows/operators) whenever a threshold must be enforced exactly.

For parallel activities the daemon collects one numeric measurement from each activity before collecting a second value from any of them. The decision summary has a limit of 1,024 bytes. If measurements are omitted, the summary includes `metricsTruncated=1` and Desktop shows a warning. Open the activity logs to check the full output.

### Connect a model

Select the model on the toolbar, choose a provider and connect it to the selected daemon. Pick a model after the daemon has checked the connection.

| Provider | Connection |
| --- | --- |
| Ollama | Install a chat model first. A native daemon defaults to `http://localhost:11434`. A containerized daemon defaults to `http://host.docker.internal:11434`. Check that the daemon can reach the listener. Set `AKOFLOW_OLLAMA_URL` on the daemon to allow a specific remote endpoint. |
| OpenRouter | Enter an API key for your OpenRouter account. |
| OpenCode Zen | Enter a Zen API key. The model selector includes models that advertise the chat completions API. |

The daemon stores connection details separately from workflow definitions. The selected model receives the goal, experiment context, activity names, image references, dependencies, resource limits, available capacity, earlier decisions' activities, numeric results and remaining budget. For generated activities, the daemon shares output filename hints only for simple redirections present in both the proposed and approved commands. If you rename an output while editing, the daemon omits both names from the hints. A revision also includes the original proposal. Local command edits, template scripts, credentials, file contents and raw logs stay out of model requests. Keep sensitive information out of names, goals, context and metric values. The goal and context appear in the run history. If the account changes while a model is running, the daemon discards its pending decision.

Each decision or revision allows at most three model calls to correct malformed or disallowed decisions. Hosted inference can incur charges even in compose mode. The optional compute budget compares cumulative HEFT estimates against your limit before submission. Actual resource charges can differ. The limit excludes provider fees.

## Use your own activities

[Download the runnable trials workflow](/downloads/harness-trials.yaml) and import it as a workflow. The image `bash:5.2` must be available to the target for a real run. Select **Harness trials** as the catalog. Approve `prepare`, `trials` and `report`, then use **One at a time**, three steps and five activities. The middle step preserves the native three-iteration loop. The example reports a count for each iteration and a sample score of 0.86.

- Start from one active workflow. Approve the activities and their dependencies. A decision can add dependencies on earlier activities. It cannot replace approved commands, images or resource assignments. The generated workflow omits recurring triggers.
- Use **Adaptive** for small batches or **Parallel exploration** for independent trials. **One at a time** enforces one logical selection per step. The scheduler determines actual placement and concurrency.
- A model can select a regular template repeatedly when you raise the per-template limit. Repetitions are independent by default. Consumers depend on all preceding copies of their prerequisites. Use `AKOFLOW_HARNESS_OCCURRENCE` to distinguish their outputs when the limit exceeds one.
- A structured Flow appears as one selection. The Harness adds it at most once. Its expanded activities or the upper bound on shared script calls count against the activity budget. Give operators stable IDs when combining them with external activities.
- Set a required result to reserve room for its prerequisites and prevent premature completion. Without one, inspect the summary to distinguish goal completion from reaching a limit.
- Print a line such as `AKOFLOW_METRIC loss=0.12` to report a finite number in a real run. Supported names are `score`, `accuracy`, `f1`, `loss`, `precision`, `recall`, `error`, `mean`, `stddev`, `count`, `quality` and `value`.

Up to four Harnesses can run independently per daemon. Cancelling one stops its planning, inference or active native execution. Versions already saved remain available. After an unexpected restart, inspect the last recorded run before retrying. The daemon marks interrupted Harnesses as failed and does not resubmit them automatically.

## Start through the API

Set `AKOFLOW_API_URL` to the daemon URL ending in `/akoflow-api` and set `AKOFLOW_API_TOKEN` to its access token. This example needs `curl` and `jq` and creates a new workflow without executing its activities.

```bash
auth="Authorization: Bearer $AKOFLOW_API_TOKEN"
catalog=$(curl --fail-with-body -sS -H "$auth" "$AKOFLOW_API_URL/harness-catalog/builtin.demo/")
echo "$catalog" | jq '.activities[] | {name, image, command, dependsOn}'
body=$(jq -n --arg version "$(echo "$catalog" | jq -r .version)" '{
  profileId: "balanced", provider: "builtin", mode: "compose",
  goal: "Prepare a sample and compare the two scores.",
  workflowId: "builtin.demo", catalogVersion: $version,
  activities: ["prepare", "baseline", "candidate", "compare"],
  requiredActivity: "compare", maxSteps: 3, maxActivities: 4,
  maxPerTemplate: 1, timeoutMinutes: 5
}')
id=$(curl --fail-with-body -sS -H "$auth" -H "Content-Type: application/json" \
  --data "$body" "$AKOFLOW_API_URL/harnesses/" | jq -er .id)
curl --fail-with-body -sS -H "$auth" "$AKOFLOW_API_URL/harnesses/$id/" | jq
```

Repeat the last request until the status changes from `running`. For simulation or execution, supply `environmentId` and change `mode` to `simulate` or `execute`. For an existing catalog, real execution requires the reviewed `catalogVersion`. POST to `/harnesses/{runId}/cancel/` to cancel.

### Start with image permissions only

For a daemon with `supportsContainers`, send this body to `POST /harnesses/` or the MCP tool `start_harness`. Replace the model ID with an available model from your connected provider. Omit the workflow ID, catalog version and template selection.

```json
{
  "profileId": "cautious",
  "goal": "Write 4, 6 and 8 to numbers.txt. In a second activity sum every line.",
  "containers": ["alpine:3.20"],
  "provider": "ollama",
  "model": "qwen2.5:3b",
  "mode": "compose",
  "reviewSteps": true,
  "maxSteps": 2,
  "maxActivities": 2,
  "timeoutMinutes": 15
}
```

### Approve a proposed step

Check that `GET /harnesses/` returns `supportsReviewSteps: true`. Add `"reviewSteps": true` to the start request. A run stays `running` while waiting for approval. Read `proposal` from `GET /harnesses/{runId}/` and review the complete batch. To accept proposal 1 for the run above, submit its exact index.

```bash
curl --fail-with-body -sS -H "$auth" -H "Content-Type: application/json" \
  --data '{"index":1}' "$AKOFLOW_API_URL/harnesses/$id/approve/" | jq
```

Only the current proposal can be approved. A duplicate or stale approval returns HTTP 409. Read the run again before deciding on another batch. Each accepted step records `approvedAt`. An editable proposal accepts an optional array of `edits` with the generated activity's exact `name` and replacement `command`. Approvals preserve the reviewed image, dependencies, environment and permissions.

For a pending generated proposal, include its exact `revision` with the index. An omitted revision is valid only on the first proposal. To ask for changes, send `{"index":2,"revision":1,"feedback":"Include every line in the sum."}` to `POST /harnesses/{runId}/revise/`. A 202 response means the daemon accepted the request. Poll until the next proposal arrives, check `revision` and `revisionError`, then approve the reviewed version. To finish with existing results, send the current index and revision with `"finish":true` instead of feedback. This requires a completed step and a pending container-based proposal.

MCP exposes `list_harnesses`, `get_harness`, `get_harness_catalog`, `list_harness_providers` and `list_harness_models`. Write access adds `start_harness`, `approve_harness_step`, `revise_harness_step` and `cancel_harness`. For approval, supply `path.runId` and `body.index` from the reviewed proposal. Supply a unique `requestId` for each new write and reuse it for retries. Configure accounts through Desktop or the dedicated provider credentials endpoint.

Use `list_harnesses` to find saved presets. Read one with `get_harness_preset`, save one with `create_harness_preset`, or pass its latest revision to `update_harness_preset`. Deletion through `delete_harness_preset` requires admin confirmation and the current revision.
