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

## Ecosystem contracts

- Start with [Ecosystem architecture](README.md#ecosystem-architecture) and
  [Daemon package boundaries](internal/README.md). Confirm the Git remote of
  each checkout before making cross-repository changes.
- When changing API payloads or execution states, check affected Desktop
  callers, supported daemon versions, and the Hub's release-sourced Desktop
  components when they consume the changed data.
- When changing publication, import, or image builds, verify the image,
  inputs, artifacts, and archived build context from a clean target runner.
- Keep plans, simulated estimates, and observed execution evidence distinct.
  Preserve scheduler versions and parameters in comparisons and exports.
- Use execution events for run counts, Hub connections for authenticated
  accounts, registrations for reporting installations, and release
  distribution metrics for downloads. Trace missing files to their object
  store, registry, or showcase host.
- Verify diagnostic changes from the originating renderer or API failure
  through Hub persistence, including sanitized context and run correlation
  where available.

## Desktop layout

- Follow the [Desktop contribution guide](https://github.com/UFFeScience/akoflow-desktop/blob/main/AGENTS.md)
  for changes to Desktop routes, details, or drawers.
- Reuse the shared `ActivityInformationSide` wrapper. Keep it mounted, use
  `open` for visibility, and retain content through the closing animation.
  Preserve full height, focus handling, keyboard dismissal, and motion
  preferences.
- Route details under the owning entity. Link owners and children separately
  in aggregate views. Reuse shared breadcrumbs and place `BackNavigation`
  immediately after them with the logical parent as fallback.
- Use tabs for sibling views of one entity. Put provisioning controls and
  history on the resource page and resolve links through persisted
  relationships for records with legacy identifiers.
