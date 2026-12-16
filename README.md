<div align="center">
  <img src="docs/static/img/brand/akoflow-readme-banner.png" alt="AkôFlow Desktop: scientific workflows across cloud, HPC, and on-premises environments" width="100%" />

  # AkôFlow

  **Containerized scientific workflows across the computing continuum.**

  <a href="https://akoflow.com/docs/changelog/"><img src="https://img.shields.io/github/v/release/UFFeScience/akoflow?display_name=tag&label=Desktop&color=111111" alt="Latest Desktop release" /></a>
  <a href="https://akoflow.com/docs/getting-started/"><img src="https://img.shields.io/badge/docs-Full%20documentation-111111" alt="AkôFlow documentation" /></a>
  <a href="https://github.com/UFFeScience/akoflow/actions/workflows/docs-checks.yaml"><img src="https://github.com/UFFeScience/akoflow/actions/workflows/docs-checks.yaml/badge.svg?branch=main" alt="Documentation checks" /></a>
  <a href="https://github.com/UFFeScience/akoflow/actions/workflows/go-checks.yaml"><img src="https://github.com/UFFeScience/akoflow/actions/workflows/go-checks.yaml/badge.svg?branch=main" alt="Backend Go tests" /></a>
</div>

<br />

<div align="center">
  <a href="https://akoflow.com/docs/changelog/"><img src="https://img.shields.io/badge/Download-Ak%C3%B4Flow%20Desktop-111111?style=for-the-badge" alt="Download AkôFlow Desktop from the changelog" /></a>
</div>

<br />

AkôFlow is an open-source engine for executing containerized scientific workflows
across the computing continuum. Developed by the UFFeScience research group at
Universidade Federal Fluminense (UFF), Brazil, it brings edge devices, local
machines, cloud Kubernetes clusters, and Slurm-managed HPC systems into the same
set of execution resources.

Define a workflow once, then compare scheduling plans that place activities near
the data, on elastic cloud capacity, or on HPC nodes. Docker and Singularity
containers let the same workflow definition move across environments. AkôFlow
captures provenance so you can trace how and where each result was produced.

[![AkôFlow capabilities: define workflows, connect activities, simulate and compare plans, run executions, record provenance, and publish results to the Hub](docs/static/img/brand/akoflow-capabilities.png)](https://akoflow.com/docs/getting-started/)

## AkôFlow Hub

Explore published workflows, compare recorded executions, and open a workflow
version in AkôFlow Desktop to run it in your own environment.

### Featured workflows
[![Explore the AkôFlow Hub for scientific workflows and recorded executions](docs/static/img/brand/akoflow-hub-explore-light.png)](https://hub.akoflow.com/)

| Result | Workflow | Hub |
| --- | --- | --- |
| <img src="docs/static/showcase/results/montage-050/mosaic-color.png" alt="Three-band astronomical mosaic" width="160" /> | **Montage 050** · Builds a three-band astronomical mosaic from 12 FITS observations across 58 activities. | [Open workflow](https://hub.akoflow.com/o/akoflow/scientific-workflows-montage-050) |
| <img src="docs/static/showcase/results/openoil-ensemble-32/mapa_probabilidade.png" alt="Oil-spill ensemble probability map" width="160" /> | **OpenOil** · Simulates oil-spill drift and weathering with a 32-member ensemble. | [Open workflow](https://hub.akoflow.com/o/akoflow/scientific-workflows-openoil-ensemble-32) |
| <img src="https://raw.githubusercontent.com/UFFeScience/akoflow-examples/f4baaf155960ca77a39b5391d8a0945cf00db9cb/scientific-workflows/opendronemap/evidence/orthophoto.png" alt="Georeferenced aerial orthomosaic of Caliterra" width="160" /> | **OpenDroneMap** · Reconstructs a georeferenced orthomosaic and a colored point cloud from 77 aerial photos. | [Open workflow](https://hub.akoflow.com/o/akoflow/scientific-workflows-opendronemap) |



[Explore the Hub](https://hub.akoflow.com/)

## Useful links

| Link | What you’ll find |
| --- | --- |
| [Full documentation](https://akoflow.com/docs/getting-started/) | Browse tutorials, guides, concepts, and reference material. |
| [Changelog and downloads](https://akoflow.com/docs/changelog/) | Release notes and installers for each Desktop version. |
| [Installation guide](https://akoflow.com/docs/installation/) | Set up Docker and install AkôFlow Desktop. |
| [Run your first workflow](https://akoflow.com/docs/guides/workflows/first-local-run/) | Execute a workflow locally in Desktop and inspect its output. |
| [Publish results to the Hub](https://akoflow.com/docs/guides/publish-results-to-hub/) | Publish a workflow version and the evidence from a recorded execution. |
| [Workflow specification](https://akoflow.com/docs/internal/workflow-spec/) | Define activities and their dependencies in a portable YAML workflow. |
| [API reference](https://akoflow.com/docs/reference/api-overview/) · [MCP](https://akoflow.com/docs/reference/mcp/) | Integrate AkôFlow with scripts, tools, and MCP clients. |

## Desktop requirements

Use Docker Desktop on macOS and Windows, or Docker Engine with Compose v2 on
Linux. Runtime archives are included with each release; no container registry is required.

## Academic context

<a href="https://github.com/UFFeScience"><img src="https://github.com/UFFeScience.png?size=128" alt="UFFeScience" width="64" align="left" /></a>

The [UFFeScience](https://github.com/UFFeScience) research group at the UFF
Institute of Computing develops open tools and research for data-intensive
science, workflows, and distributed computing.

<br clear="left" />

<a href="https://github.com/UFFeScience/akoflow/graphs/contributors"><img src="https://img.shields.io/github/contributors/UFFeScience/akoflow?label=contributors&color=111111" alt="AkôFlow contributors" /></a>
&nbsp;
<a href="https://github.com/UFFeScience/akoflow/graphs/contributors">Meet the contributors →</a>

<br /><br />

<a href="https://github.com/UFFeScience/akoflow/graphs/contributors"><img src="https://contrib.rocks/image?repo=UFFeScience/akoflow" alt="AkôFlow contributor avatars" /></a>

## Cite AkôFlow

If AkôFlow contributes to your research, please cite:

```bibtex
@inproceedings{ferreira2024akoflow,
  author    = {Ferreira, Wesley and Kunstmann, Liliane and Paes, Aline and Bedo, Marcos and de Oliveira, Daniel},
  title     = {AkôFlow: um Middleware para execução de Workflows científicos em múltiplos ambientes conteinerizados},
  booktitle = {Proceedings of the 39th Brazilian Symposium on Databases (SBBD)},
  pages     = {27--39},
  year      = {2024},
  doi       = {10.5753/sbbd.2024.241126}
}
```

[Read the publication](https://doi.org/10.5753/sbbd.2024.241126).
