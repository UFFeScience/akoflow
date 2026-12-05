---
title: Instance management
description: Configure an AkôFlow instance, export and import sanitized snapshots, switch instances, and reset local state.
---

# Instance management

An AkôFlow **instance** is one control-plane installation and its catalog. Its identity contains an ID, name, optional description, organization and location, plus the transfer relay buffer. The Engine creates an identity automatically from the machine hostname during startup; the Desktop cannot proceed when `GET /instance/` is unavailable.

## Instance states

```mermaid
stateDiagram-v2
  [*] --> writable
  writable --> snapshot: export
  snapshot --> writable: activate default
  writable --> read_only: switch
  read_only --> writable: activate default
  writable --> resetting: factory reset
  resetting --> writable
  snapshot --> [*]: import to another Engine
```

The states above correspond to the activation endpoints returned by `GET /instances/`. The writable state is the normal one. A snapshot is read-only by design; switch back to the writable default through the activation endpoint when you want to continue editing. Factory reset is irreversible; export a sanitized snapshot before you trigger it.

Set these variables for the API examples:

```bash
export AKOFLOW_API_URL='http://127.0.0.1:<daemon-port>/akoflow-api'
export AKOFLOW_API_TOKEN='<daemon-token>'
```

## Inspect the active identity

### Using AkôFlow Desktop

Open **Settings → General**. The current interface exposes the workspace transfer relay setting; instance identity fields are read through the Engine but are not currently editable as a separate Desktop form.

The relay is an in-memory buffer per active transfer. It streams source output to destination input and does not persist the transferred payload. The default is 8 MiB; accepted values are 5–64 MiB.

### Using the API

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $AKOFLOW_API_TOKEN" \
  "$AKOFLOW_API_URL/instance/"
```

The response includes `serverVersion`, which matches the `AKOFLOW-SERVER` response header. Use it when reporting a problem. It identifies the running build and is not an editable instance setting.

To change the relay size, preserve the editable identity fields returned by `GET`, then send them with the new buffer size:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $AKOFLOW_API_TOKEN" \
  -H 'Content-Type: application/json' \
  -X PUT "$AKOFLOW_API_URL/instance/" \
  -d '{
    "id":"akoflow-lab",
    "name":"AkôFlow lab",
    "description":"Research control plane",
    "organization":"Example Lab",
    "location":"Niterói",
    "transferBufferBytes":8388608
  }'
```

`id` and `name` are required. A zero buffer selects the 8 MiB default; values outside 5–64 MiB return `422 Unprocessable Entity`.

## Personal preferences

Theme and graph animation are associated with a stable browser-profile client ID, not with an authenticated user account. Desktop saves them in local storage immediately and attempts to synchronize them with the Engine. If the Engine is offline, local preferences keep the interface usable.

### Using AkôFlow Desktop

1. Open **Settings → General**.
2. Select **Light** or **Dark**.
3. Turn **Graph animation** on or off.

### Using the API

The client ID must contain 8–128 characters. The only accepted themes are `light` and `dark`.

```bash
CLIENT_ID='docs-client-01'

curl --fail-with-body \
  -H "Authorization: Bearer $AKOFLOW_API_TOKEN" \
  -H 'Content-Type: application/json' \
  -X PUT "$AKOFLOW_API_URL/user-preferences/$CLIENT_ID/" \
  -d '{"theme":"dark","animationsEnabled":false}'

curl --fail-with-body \
  -H "Authorization: Bearer $AKOFLOW_API_TOKEN" \
  "$AKOFLOW_API_URL/user-preferences/$CLIENT_ID/"
```

## Export a sanitized instance

### Using AkôFlow Desktop

1. Open **Settings → Data management**.
2. Optionally enable **Include artifact files**. Large artifact stores can produce a large ZIP.
3. Select **Export instance ZIP**.

The Engine uses SQLite `VACUUM INTO` to create a consistent database snapshot. Tokens, private keys, credential references and connection secrets are redacted. The ZIP manifest records that credentials were not included. Including artifacts adds artifact files but does not restore credentials.

### Using the API

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $AKOFLOW_API_TOKEN" \
  "$AKOFLOW_API_URL/instances/default/export/?includeArtifacts=false" \
  --output akoflow-instance.zip
```

The response is `application/zip`, not JSON. A failure after streaming begins may appear as a truncated invalid ZIP, so validate the resulting archive before retaining it as a backup.

## Import and open a read-only snapshot

Import does not replace the active database. It validates the ZIP format, manifest, redaction marker, database checksum and database schema, then stores a separate read-only snapshot.

### Using AkôFlow Desktop

1. In **Settings → Data management**, select **Choose instance ZIP**.
2. Choose an AkôFlow ZIP. The new card appears under **Available instances**.
3. Select **Open read-only snapshot** and confirm the daemon restart.
4. To leave it, return to the same section and select **Return to writable instance**.

The Desktop waits up to 90 seconds for the daemon after switching. When server-side restart is unavailable it asks you to restart the daemon yourself.

### Using the API

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $AKOFLOW_API_TOKEN" \
  -H 'Content-Type: application/zip' \
  --data-binary @akoflow-instance.zip \
  "$AKOFLOW_API_URL/instances/import/"

curl --fail-with-body \
  -H "Authorization: Bearer $AKOFLOW_API_TOKEN" \
  "$AKOFLOW_API_URL/instances/"

SNAPSHOT_ID='<id returned by import>'
curl --fail-with-body \
  -H "Authorization: Bearer $AKOFLOW_API_TOKEN" \
  -X POST "$AKOFLOW_API_URL/instance-activations/$SNAPSHOT_ID/"
```

Import accepts at most 8 GiB compressed data, at most 10,000 archive entries, and at most 64 GiB expanded data. Symbolic links and unsafe or unsupported archives are rejected with `422`. Activation returns `202 Accepted` with `instance` and a `restarting` boolean.

## Back up and restore the writable instance

1. Open **Settings → Data management → Managed backups**. Enter a directory on the daemon host, choose the interval in hours, set how many backups to keep, and save the settings. Use a mounted directory for backups that need to survive replacement of the daemon container. Set the interval to zero for manual backups only.
2. Select **Back up now**. The ZIP holds the catalog and instance metadata from a consistent SQLite snapshot, even while the daemon is serving writes. Check the last result and the retention count. Scheduled backups use the same format and report their result separately.
3. To restore, select a saved backup and choose **Preview backup restore**. For a ZIP copied from elsewhere, import it and choose **Preview restore** on its snapshot card. The daemon validates the format version, database checksum, schema and SQLite integrity before presenting the preview.
4. Compare the record counts and review the external dependencies. Stop active runs and infrastructure operations. Confirm the replacement and queue it. Restart the daemon if your installation does not restart it automatically.
5. Once the daemon is available, check **Last restore**. The catalog reflects the verified backup. In-flight jobs are cancelled, surviving workspace references are pinned, and execution schedules are paused for review.

Managed backups contain database records. Restore artifact files, external storage, runtime volumes, images, plugins and credentials separately. The restore does not copy even the optional artifact files of a portable ZIP into active storage.

The daemon keeps a private `pre-restore-*.sqlite` recovery database under `AKOFLOW_INSTANCE_ARCHIVE_ROOT` (by default the `instances` directory beside the database). It automatically returns to the previous database if initialization of the replacement fails. For a manual recovery, stop the daemon, preserve the current database and its SQLite sidecars elsewhere, then copy the recovery database to `AKOFLOW_DATABASE_PATH` before starting the daemon. The private recovery copy can contain live configuration. Store it with the same permissions as the live database.

## What read-only means

An active imported snapshot is for inspection. The Desktop displays an archive banner, hides or guards editing controls, and leaves read access available. At the HTTP layer, every non-`GET` request returns:

```json
{"error":"the selected instance is a read-only snapshot"}
```

with status `423 Locked`. The sole write exception is `POST /instance-activations/{instanceId}/`, which lets you return to `default` or select another snapshot. Credentials are redacted, so connection and execution actions cannot work from the imported copy.

## Factory reset

:::danger Permanent local deletion
Factory reset permanently removes the active AkôFlow catalog, environments, workflows, plans, runs, artifacts metadata, managed credentials and personal preferences. Export a snapshot first if any state must be retained. External SSH key files are retained only when they are outside the Engine-managed credential directory; the Desktop specifically notes that external SSH key files remain.
:::

### Using AkôFlow Desktop

1. Open **Settings → Danger zone**.
2. Read the deletion summary.
3. Confirm the reset using the control shown by the application.

### Using the API

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $AKOFLOW_API_TOKEN" \
  -X POST "$AKOFLOW_API_URL/factory-reset/"
```

Success is `204 No Content`. The endpoint returns `503` when reset support is unavailable and `422` when the reset operation fails. It cannot run while a read-only snapshot is active because the read-only guard returns `423` first.

## Instance settings in Desktop

Settings groups ordinary preferences separately from instance data and destructive controls.

![Desktop settings overview](/img/interface/operations/settings.png)

Use **Data management** for instance data and transfer settings. Use **Danger zone** only for high-impact operations such as reset, after reviewing the confirmation text.

![Instance data management settings](/img/interface/operations/settings-data.png)

![Danger zone with protected instance actions](/img/interface/operations/settings-danger.png)

Project and contributor information is available under **Credits** and does not affect instance state.

![Desktop credits and project information](/img/interface/operations/settings-credits.png)
