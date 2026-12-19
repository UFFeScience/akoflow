# AkôFlow repository guidance

## Auxiliary tooling language

- Use Go for repository tooling, scientific analysis, calibration, data exports, and their tests.
- Do not introduce new Ruby scripts or require Ruby to run these tools. Maintain or migrate existing functionality in Go while preserving scientific contracts, provenance, and safety checks.
- This is the user's persistent repository preference; do not replace Go tooling with Ruby in future work.

## Contribution workflow

- Every repository change follows `ISSUE -> BRANCH -> PR`.
- Create or identify the GitHub issue before implementation.
- Create a dedicated branch linked to that issue; do not implement directly on `main`.
- Open a pull request from that branch and link it to the issue.
- Do not bypass this sequence unless the user explicitly instructs otherwise for a specific change.

## Documentation diagrams

- Use Mermaid for architecture, lifecycle, hierarchy, relationship, state, and flow diagrams in the documentation.
- Keep diagrams monochromatic. Use `#151515` for text, borders, arrows, and emphasized fills; `#ffffff` for the page and primary nodes; and `#f2f2f2` for neutral secondary nodes.
- When an emphasized node uses a `#151515` fill, use `#ffffff` text.
- Do not use Mermaid's default colored node palette. Define and apply `classDef` styles explicitly, and set `linkStyle default stroke:#151515,stroke-width:2px,color:#151515`.
- Keep the global Mermaid theme in `docs/docusaurus.config.ts` and the responsive centering rules in `docs/src/css/custom.css` intact so unclassified diagrams follow the same palette and alignment automatically.
- Keep Mermaid diagrams visually editorial rather than default-looking: compact centered composition, restrained technical-grid background, rounded monochrome nodes, subtle depth, clear hierarchy, and clean labeled connectors. Do not introduce decorative color.
- Prefer one Mermaid source in the Markdown or MDX page. Do not maintain a duplicate SVG and Mermaid version of the same diagram.
- Keep labels short, preserve meaningful arrow direction, and verify the rendered diagram at desktop and narrow widths.
- Use a static SVG only when Mermaid cannot express the visual faithfully, such as a branded illustration or a precise quantitative graphic. Document the exception next to the source.

## Branch naming

- Name every branch exactly `AKO-<ISSUE_ID>`, for example `AKO-199` for issue #199.
- Never use the `codex/` prefix or append descriptive suffixes.
- Identify the issue before creating a branch. If one issue spans multiple repositories, use the same branch name in each repository.

## Ecosystem architecture

| Repository | Ownership |
| --- | --- |
| [akoflow](https://github.com/UFFeScience/akoflow) | Go daemon, HTTP API, CLI, control plane, schedulers, execution providers, and documentation site. The daemon starts in `cmd/server` and the CLI in `cmd/akoflow`. |
| [akoflow-desktop](https://github.com/UFFeScience/akoflow-desktop) | Electron and React client, instance selection, and local runtime bootstrap. |
| [akoflow-hub](https://github.com/UFFeScience/akoflow-hub) | Web application and API for workflow publication, experiment results, execution sharing, and usage telemetry. |
| [akoflow-examples](https://github.com/UFFeScience/akoflow-examples) | Runnable workflow definitions and their supporting files. |
| [S3 uploader](https://github.com/UFFeScience/akoflow-driver-s3-uploader), [GCS uploader](https://github.com/UFFeScience/akoflow-driver-gcs-uploader), [Dataverse uploader](https://github.com/UFFeScience/akoflow-driver-dataverse-uploader) | Standalone containerized upload utilities. |

Check the Git remote to identify a checkout. Local directory names can differ
from repository names. See the [daemon package boundaries](internal/README.md)
for ownership within the Go codebase.

### Desktop, daemon, and Hub contracts

The Desktop renderer requests infrastructure operations through the daemon
API. Electron main handles local Desktop bootstrap, including detection of
Docker and Compose and startup of the pinned runtime stack. When changing API
fields or execution states, verify the renderer against the daemon versions
it is expected to use. For example, a daemon with strict JSON decoding can
reject a request containing an unfamiliar field such as `fileRetention`.

The Hub incorporates selected Desktop execution components. Its
[Desktop source configuration](https://github.com/UFFeScience/akoflow-hub/blob/main/desktop-source.json)
tracks the release channel of this repository. When changing a shared
execution view or its data, check the version consumed by the Hub and the
published data it renders.

### Publication and reproducible execution

A published workflow version describes the workflow. Running it on another
machine also requires that the target runner can obtain the executable image,
input data, and any other referenced artifacts. A prebuilt image already
contains files added by its Dockerfile. For example, if a Dockerfile copies
`benchmark.py` into the image, pulling that image supplies the script.
Rebuilding requires access to the original build context, which the daemon
resolves from its archived context by digest. Verify portability by importing
the publication and running it on a runner with an empty image cache.

A scheduling plan records placement and scheduling decisions. A simulation
estimates behavior under a specified topology, resource profiles, and model
parameters. A real run records observed events, timings, and outputs. When
comparing scheduler results, record the scheduler and its configuration,
including the version or variant used in comparisons involving AkôScore and
PRISM-CC. Label simulated and measured evidence explicitly.

### Records, telemetry, and storage

- A daemon run, a published workflow version, an experiment result, and an
  execution share are different records. Use the execution event source when
  counting starts, completions, or failures. The Hub catalog covers published
  records, while the daemon also has local workflows and runs.
- Desktop connections identify authenticated Hub accounts. Telemetry identifies
  reporting installations, and one installation can report multiple versions
  over time. Use release distribution metrics for downloads and telemetry
  registrations for installations that began reporting.
- Execution provenance tracks how results were produced. Desktop renderer
  errors and failed daemon API calls follow separate diagnostic paths. When
  changing diagnostics, verify the persisted event and its correlation with
  the run where available. Sanitize error messages and stack traces before
  transmission.
- In the Hub deployment, PostgreSQL holds application records and MinIO provides
  S3-compatible object storage. Container images may come from a scientific
  registry. Hosted showcase files and backups have their own storage and
  lifecycle. When a published page opens but a file or image fails to load,
  trace the reference to the service that serves that object.

### Desktop layout and navigation

- Use the shared `ActivityInformationSide` for side menus and detail drawers.
  Keep it mounted, control visibility with `open`, and retain the previous
  selection during the closing animation. Preserve full-height layout, focus,
  keyboard dismissal, and reduced-motion behavior.
- Route details under their owning entity. A provisioning operation belongs to
  its resource at `/resources/:resourceId/provisioning/:instanceId`. Aggregate
  lists show the owner and child as separate links so either can be opened
  directly.
- Show the full ownership chain in breadcrumbs. Link the ancestors and render
  the current page as text. Use `CloudEnvironmentBreadcrumbs` or
  `DetailBreadcrumbs`, followed immediately by `BackNavigation` with the
  logical parent as its fallback.
- Use tabs for sibling views of one entity. Keep environment provisioning as
  an index and put provisioning actions, configuration, instances, and
  operation history on the owning cloud resource page. Resolve legacy IDs
  through persisted relationships so links still reach the correct details.

See the [Desktop contribution guide](https://github.com/UFFeScience/akoflow-desktop/blob/main/AGENTS.md)
for the implementation rules.

## Workflow operators

- Preserve existing DAGs, YAML round trips and the shared activity diagram and card design. Keep one stacked card per logical activity. Show aggregate information and let users select an occurrence from its details.
- Carry operator semantics and occurrence IDs through creation, planning, independent resource allocation, monitoring, data, logs, metrics, API, CLI, MCP and Hub import/export. Reuse existing views and drawers.
- Include a runnable YAML example, positive and negative tests for every new operator. Measure coverage before and after, increase it without regressions, and verify actual execution locally and on the homeserver. Report unverified surfaces explicitly.
- Maintain backward compatibility with published releases. Remove unreleased experimental syntax, aliases and examples when superseded, including changes only present on main.
- Expose every implemented capability via both API and MCP. Test creation, editing, duplication and release workflow compatibility.

- AkôFlow: keep a single authored command per activity. Bash is only the command to execute. Store iteration counts, collections, conditions and all orchestration in structured YAML fields independent of the command. Preserve both independently in UI, API, MCP, edit and duplicate. Never present generated executor glue as the authored command. Prefer a flat desktop workspace with compact contextual actions.
