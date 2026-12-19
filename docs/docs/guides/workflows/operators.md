---
title: Workflow operators
description: Configure decisions, iteration, synchronization and events with runnable YAML and interactive Hub examples.
---

# Workflow operators

These examples require a daemon and Desktop with structured flow support. Existing DAGs still use `dependsOn`. Keep schedules in `spec.triggers`.

Open **Workflows → Create workflow → Add first step**, choose an operator and edit its settings. Use **+** on a node to append another step. The Bash field changes only the named activity's `run`. The operator in `spec.flow.steps` controls its calls. Edit saves a new version. Duplicate gives the copy a new identity.

Open an example in the [Hub gallery](https://hub.akoflow.com/operators), download its YAML and import it into Desktop. Review the image and commands before planning a real run. The examples use Bash 5.2. They do not start automatically. For API validation, post the document to `/akoflow-api/workflow-definitions/preview/` as JSON or use MCP `preview_workflow`. The creation and revision tools are `create_workflow` and `revise_workflow`.

## if

Change the check activity to exit 0 to run work or exit 1 to run finish. Other exit codes fail the decision.

[Inspect if in the Hub](https://hub.akoflow.com/operators/if)

```yaml
name: example-if
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "work ${AKOFLOW_ITEM:-} ${AKOFLOW_PARAM_RATE:-} ${AKOFLOW_ITERATION:-}"
    - name: finish
      run: echo done
    - name: check
      run: exit 0
  flow:
    steps:
      - if:
          activity: check
        then:
          - activity: work
        else:
          - activity: finish
```

## switch

The selector exits with code 7. AkôFlow runs work for that case and finish for other codes. Add cases keyed by exit code.

[Inspect switch in the Hub](https://hub.akoflow.com/operators/switch)

```yaml
name: example-switch
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "work ${AKOFLOW_ITEM:-} ${AKOFLOW_PARAM_RATE:-} ${AKOFLOW_ITERATION:-}"
    - name: finish
      run: echo done
    - name: fail
      run: exit 7
  flow:
    steps:
      - operator: switch
        activity: fail
        cases:
          "7":
            - activity: work
        default:
          - activity: finish
```

## repeat

AkôFlow runs work three times. Change maxIterations to change the count. Select the stack to inspect a particular iteration.

[Inspect repeat in the Hub](https://hub.akoflow.com/operators/repeat)

```yaml
name: example-repeat
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "work ${AKOFLOW_ITEM:-} ${AKOFLOW_PARAM_RATE:-} ${AKOFLOW_ITERATION:-}"
  flow:
    steps:
      - repeat:
          maxIterations: 3
          steps:
            - activity: work
```

## foreach

AkôFlow passes red, blue and green to the same command in AKOFLOW_ITEM. Edit items to change the collection. Set maxParallel to cap concurrent tasks.

[Inspect foreach in the Hub](https://hub.akoflow.com/operators/foreach)

```yaml
name: example-foreach
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "work ${AKOFLOW_ITEM:-} ${AKOFLOW_PARAM_RATE:-} ${AKOFLOW_ITERATION:-}"
  flow:
    steps:
      - operator: foreach
        items:
          - red
          - blue
          - green
        steps:
          - activity: work
```

## matrix

Combine two rates with two models to plan four tasks. Each task reads AKOFLOW_PARAM_RATE and AKOFLOW_PARAM_MODEL. At most two run concurrently.

[Inspect matrix in the Hub](https://hub.akoflow.com/operators/matrix)

```yaml
name: example-matrix
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "$AKOFLOW_PARAM_RATE $AKOFLOW_PARAM_MODEL"
  flow:
    steps:
      - operator: matrix
        parameters:
          rate:
            - 1
            - 2
          model:
            - a
            - b
        steps:
          - activity: work
        maxParallel: 2
```

## pipeline

Each item passes through work and finish in order. Independent items can overlap when resources are available.

[Inspect pipeline in the Hub](https://hub.akoflow.com/operators/pipeline)

```yaml
name: example-pipeline
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "work ${AKOFLOW_ITEM:-} ${AKOFLOW_PARAM_RATE:-} ${AKOFLOW_ITERATION:-}"
    - name: finish
      run: echo done
  flow:
    steps:
      - operator: pipeline
        items:
          - red
          - blue
          - green
        steps:
          - activity: work
          - activity: finish
```

## quorum

Both participants must succeed because minimum is 2. Set minimum to 1 to accept one successful participant.

[Inspect quorum in the Hub](https://hub.akoflow.com/operators/quorum)

```yaml
name: example-quorum
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "work ${AKOFLOW_ITEM:-} ${AKOFLOW_PARAM_RATE:-} ${AKOFLOW_ITERATION:-}"
    - name: finish
      run: echo done
  flow:
    steps:
      - operator: quorum
        steps:
          - activity: work
          - activity: finish
        minimum: 2
```

## try

The first activity exits with code 7. AkôFlow runs work as the failure handler and then runs finish for cleanup.

[Inspect try in the Hub](https://hub.akoflow.com/operators/try)

```yaml
name: example-try
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "work ${AKOFLOW_ITEM:-} ${AKOFLOW_PARAM_RATE:-} ${AKOFLOW_ITERATION:-}"
    - name: finish
      run: echo done
    - name: fail
      run: exit 7
  flow:
    steps:
      - operator: try
        steps:
          - activity: fail
        catch:
          - activity: work
        finally:
          - activity: finish
```

## wait

After work, the workflow waits one second before releasing finish. Change delay to adjust the pause.

[Inspect wait in the Hub](https://hub.akoflow.com/operators/wait)

```yaml
name: example-wait
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "work ${AKOFLOW_ITEM:-} ${AKOFLOW_PARAM_RATE:-} ${AKOFLOW_ITERATION:-}"
    - name: finish
      run: echo done
  flow:
    steps:
      - activity: work
      - operator: wait
        delay: 1s
      - activity: finish
```

## webhook

Start the run, open the pending webhook and submit the JSON body `{"batch":"sample","count":3,"approved":true}` to its displayed URL before the five minute timeout. Keep the run URL and credentials private.

[Inspect webhook in the Hub](https://hub.akoflow.com/operators/webhook)

```yaml
name: example-webhook
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "Preparing import"
    - name: receive
      run: |
        set -eu
        test "$AKOFLOW_WEBHOOK_JSON" = "$(cat webhook.json)"
        echo "Webhook validated"
    - name: finish
      run: |
        set -eu
        test -s "$AKOFLOW_ROOT"/flow-files/*/webhook.json
        echo "Received webhook.json"
  flow:
    steps:
      - activity: work
      - operator: webhook
        id: receive-batch
        timeout: 5m
        webhookFields:
          batch: string
          count: integer
          approved: boolean
        activity: receive
      - activity: finish
```

## approval

Start the run and open the pending approval in the execution monitor. Approve it within five minutes to release finish.

[Inspect approval in the Hub](https://hub.akoflow.com/operators/approval)

```yaml
name: example-approval
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "work ${AKOFLOW_ITEM:-} ${AKOFLOW_PARAM_RATE:-} ${AKOFLOW_ITERATION:-}"
    - name: finish
      run: echo done
  flow:
    steps:
      - activity: work
      - operator: approval
        timeout: 5m
      - activity: finish
```

## subworkflow

The reference selects the local process block. Its two activities run in the current workflow. Edit blocks.process to change that sequence.

[Inspect subworkflow in the Hub](https://hub.akoflow.com/operators/subworkflow)

```yaml
name: example-subworkflow
spec:
  namespace: science
  image: bash:5.2
  activities:
    - name: work
      run: echo "work ${AKOFLOW_ITEM:-} ${AKOFLOW_PARAM_RATE:-} ${AKOFLOW_ITERATION:-}"
    - name: finish
      run: echo done
  flow:
    steps:
      - operator: subworkflow
        reference: process
    blocks:
      process:
        - activity: work
        - activity: finish
```
