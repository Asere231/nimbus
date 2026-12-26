# Changelog

## Unreleased

### The 2D map is the same city as 3D (2026-12-26, not merged yet)

- **Changed**: the 2D map fills the window and shows the city of the 3D view from above: the
  same coast, streets and landmarks, with every resource in the same place in both. Each
  resource moves once, to where it is in 3D.
- **Added** in 2D: a ring under every resource, a column of light over what failed, is being
  built or is stopped, curved connections with a mark at both ends, and night.
- **Changed**: it draws faster. With 5,153 resources a whole city moves at about 81 frames a
  second on an AMD Radeon, where it was 58, and a street at 144, where it was 40. Opening it
  takes longer, 3.1 s where it was 1.6.

### Views that can be taken out (2026-12-26)

- **Changed**: 3D and the 2D map no longer use each other's files, and neither does what they
  share. Either can be deleted, or both, and Classic and the server stay as they are.
  `docs/VIEWS.md` lists the files for each case and `test/views/remove.mjs` does it in a copy.
  Nothing looks different. Files were renamed: `flat-` is the 2D map's, `world-` the 3D
  view's, `art-` the buildings and `map-` what both share.
- **Changed**: the 2D map asks for the strong graphics card, as 3D did. Chrome on Windows
  ignores it, and `docs/TROUBLESHOOTING.md` says which Windows setting it does follow.

### The 3D map on Windows (2026-12-26)

- **Fixed**: the back of the avenue's covered walk showed a line of dots on an AMD Radeon.
  Its floor and its wall ended on one plane, and the graphics card chose between them.

### People walk (2026-12-25)

- **Changed**: people in the 3D streets have legs that swing, arms that swing the other way,
  and steps as long as the way they go, so no foot slides. At the end of their way they turn
  round in a second and no longer flip. Donkeys and riders' horses move their legs too. The
  graphics card does it, and the frame rate is what it was.

### A quarter of namespaces keeps its shape (2026-12-25)

- **Changed**: in 3D, one namespace more moves 20% of its quarter on average, where it moved
  66%, and more than half of it in 9 of 125 tries, where it was 85. One queue more moves 2%.
  Each yard stands in a slot its ID picks, and a quarter grows by whole parts. The price is
  room, so a quarter with only one or two yards is packed as before. The 2D map is as it was.
- **Fixed**: the smallest houses could stand a hand's breadth over the edge of a quarter.

### A replay goes on at once (2026-12-26)

- **Changed**: one step of a replay takes about 0.1 s in 3D where it took 0.6 s, and 0.15 s
  at 1,000 resources. The ground is laid out once for a run, and a step changes only what
  stands on it. The hills no longer move when a city appears.
- **Fixed**: a change that was drawn within a frame of happening put an error in the console.

### Four AWS network types, and one refused (2026-12-26)

- **Added**: Elastic IP addresses (`aws_eip`), network ACLs (`aws_network_acl` and its
  rules) and the rest of a route (`ReplaceRoute`, IPv6 ranges, an instance as target). A NAT
  gateway needed an address, so Terraform could not make one before. They are recorded and no
  packet moves, but what depends on what is enforced: an address in use cannot be released, a
  NAT gateway in a VPC with no internet gateway reads `failed` with the reason, and a subnet
  always has exactly one network ACL. New example: `examples/terraform/aws-network`.
- **Added**: a route whose target is gone stays and reads `blackhole`, in the API and in
  the route table's inspector. A route has no id in AWS, so it is a road there and not a building.
- **Fixed**: a route and an association sent at once for one route table could lose each other.
- **Changed**: a route to something that is not there is refused, as on AWS.
- **Changed**: a private endpoint connection is refused on every Event Grid parent. A topic,
  a domain and a partner namespace stored one that decided nothing.

### A deleted Log Analytics workspace (2026-12-26)

- **Fixed**: nothing forgot a workspace's rows, so one deleted for good and created again
  answered with the old ones. A delete with `force=true` forgets them now. az sends it for
  `--force`, Terraform with the feature `permanently_delete_on_destroy = true`.
- **Added**: a delete without it is Azure's soft delete. For 14 days the workspace is among
  the `deletedWorkspaces`, and creating it again in the same group and region, or
  `az monitor log-analytics workspace recover`, brings back its settings and its rows.
  So does a plain `terraform destroy` and `apply`, which is what Azure does too.

### An Azure VM is switched off and on (2026-12-26)

- **Added**: `deallocate`, `powerOff`, `start` and `restart` of an Azure VM stop and start its
  container, and the instance view says `VM deallocated`, `VM stopped` or `VM running`. They
  answered 200 and did nothing. The disk is kept, and the map draws the machine stopped. A
  restart of a machine that is off is 409; that code is Nimbus's choice.
- **Fixed**: an update of a VM, a tag or a size, replaced its container and lost its files.
- **Fixed**: custom data runs at the first boot only, as on Azure, and a later boot keeps the
  log of the first.
- **Fixed**: a tag taken away in Terraform stayed, and every plan after wanted it gone. The
  tags of a PATCH are the whole set.

### A city's banner covers no resource (2026-12-25)

- **Fixed**: in 3D the banner of a city hid the resources behind it. Close to a city it is
  now a small see-through chip over the landmark or at the edge of the screen: the cloud,
  the number, and what has failed or is being built. It opens under the pointer or at a
  tap, and only the chip takes the click. From afar the whole banner hangs on open ground.

### The 3D map, eight better ways to read it (2026-12-25)

- **Changed**: Fit fills the window with every city whole, from above, and names the
  largest quarters.
- **Changed**: in 3D a quarter stands in the order of its work: the entrance at the
  front, then compute, then data and queues, and the offices behind.
- **Changed**: from far off, the connections between two quarters are one ribbon with
  their number. They open when you come near or select one end. What has failed, and a
  connection that is not up, always stands by itself.
- **Changed**: the cloud buttons follow the camera in 3D and on the map: the city before
  you is the one lit, and the one Classic opens with.
- **Added**: a rider goes on from a function to what it called. The record names the
  caller (`callerId`) where the credential was given to that one resource: a Lambda, an
  EC2 instance, an Azure VM with an identity of its own, a Compute Engine instance, a
  Cloud Run service or a Cloud Function. For every other call it names nobody.
- **Added**: the record of a DynamoDB, SQS or CloudWatch Logs call names the table, the
  queue or the log group. Those calls all post to `/`.

- **Added**: the people on a queue's steps are the messages that wait in it, and the
  plaque has the number. Nimbus reports it at `/api/queues` for SQS, storage and Service
  Bus queues, and for Service Bus and Pub/Sub subscriptions: waiting, with a consumer or
  not due yet, and dead-lettered. The seven people who always stood there are gone.
- **Changed**: the night has depth. Walls are pale on the side of the moon and dark behind,
  there is light before the door of what works, and the ring round what you select shines.
- **Added**: the live test of the map, `test/map-live`, which holds every resource of a
  running Nimbus against six checks in a real Chrome. See `docs/MAP-LIVE-TEST.md`.
- **Fixed**, and found by it: a click on a name plate or a banner chooses what it names, not
  what is behind it. On the 2D map a click belongs to the building that is painted there.
  A quarter that is chosen always has its name, however much it holds. A subnet is
  Ῥεγεών, with the breathing that was approved.
- **Fixed**, and found by it: an SQS queue is joined to the dead letter queue its
  RedrivePolicy names. AWS keeps that policy as text, and the map did not look inside. On
  the 2D map a chosen building has its name from any distance, and on a phone every city has
  its name from above.
- **Fixed**: `sts:AssumeRole` takes only a `RoleSessionName` that STS takes: 2 to 64
  letters, digits and `_+=,.@-`.

### Buildings for what a resource does, tested live (2026-12-25)

- **Changed**: every type stands as a historical building with the same work, 85 kinds,
  in 3D and on the map, which draws the same models. See the mapping and the catalogue.
- **Added**: the AWS and Google Cloud cities have a landmark each. What is not known of
  them is written in the catalogue. Parish churches and baths are scenery.
- **Added**: a chariot runs when Nimbus records that a function ran.
- **Added**: the record of a call to a function, an app, a storage account, a vault or a
  topic says which one was reached. Every Lambda run is recorded, whoever asked for it.
- **Fixed**: a setting that holds another resource's exact address, such as `DB_HOST`, a
  connection string or a queue's URL, is a connection to it. It was none, or left for outside.
- **Fixed**: the services of a storage account were counted and never drawn.
- **Fixed**: without `--persist`, a container that polls pushed what was built out of the
  record, so a run in the list could not be replayed, and no run ended.
- **Fixed**: a deleted building nearly never left its ruin.
- Every type was tried live, one at a time: 194 of 199 pass, 5 cannot be made. See
  `docs/MAP-LIVE-TEST.md`.

### The map in 3D (2026-12-24)

- **Added**: a 3D view beside the map and Classic, and the page opens in it.
  The same empire as a real city: fly in from the sea, come down to a street,
  walk round Hagia Sophia. The choice of view is remembered.
- **Added**: plain houses, an avenue with forums, a race course, an aqueduct and
  suburbs fill the city. They are scenery: no name, no click, no count.
- **Added**: an opening flight, once in a visit. Any input ends it, and reduced
  motion leaves it out.
- **Changed**: in 3D the world fills the window. Places, filters, activity,
  inspector, legend, small map and replay open over it, with a key each, and stay
  as they were left.
- **Changed**: the 3D cities are round and uneven, on a winding coast with
  harbours, farther apart, joined by country roads that are only scenery.
- **Added**: in 3D the connections fly over the roofs with their kind and state, and
  every resource has a ring of light in its cloud's colour.
- **Fixed**: a replay on a server in long use began without its cities.
- **Fixed**: Reset took away the subscription, the account and the project until
  the next start.
- **Fixed**: Reset left containers running with no resource behind them. It now
  stops them first, in all three clouds.
- **Fixed**: Reset left what was stored. A bucket, table, queue, vault or account made
  again under the same name is now empty, in all three clouds.
- **Added**: Nimbus answers only to names nobody else can register, so a web page
  cannot reach it under a name of its own. `--allow-host` adds a name, such as a
  Tailscale one. **Changed**: any other name now gets 403.
- **Fixed**: another web page open in the browser could reset Nimbus, or change
  its plan and runs. The visualizer now refuses writes from other sites.
- **Fixed**: flying to a building could end with another one in front of it.
- **Added**: trackpad gestures on the map in Chrome and Safari: pinch to zoom,
  two fingers sideways to move.
- **Added**: a column of light with a sign stands over everything that failed, is
  being built or is stopped, and the banners of cities and quarters count them.
- **Added**: several replicas or nodes are as many houses on one plot, and a large
  machine is a taller one. Both come only from a field of the resource.
- **Added**: Night, a button in 3D: moonlight, lamps on the avenue and lit windows.
- **Changed**: in 3D the connections are faint until something is chosen, and then
  each banner names both ends. What is not asked for lies low as a ground plan.
- **Changed**: the 3D picture has fewer pixels while the camera moves, and all of
  them when it stops: two to three times as many frames on a 2x screen.
- **Changed**: the Reset button is called "Delete all", which is what it does.
- **Fixed**: the search finds networks and subnets too.
- **Fixed**: on a phone three panels could not be reached, and buttons were too
  small for a finger.
- **Added**: the map tells a screen reader what was chosen, and the keyboard has
  a way past the toolbar.
- Same resources, facts, connections and riders as the 2D map. Drawn with
  Three.js r188, vendored, so it works offline.

### The map (2026-12-24)

- **Added**: the visualizer opens on an animated map of every cloud at once, a
  Byzantine empire with the real name and type on every building. It pans,
  zooms, searches, replays runs, and works by keyboard and from a list.
- **Added**: connections run as roads, along the streets and through the city
  gates. Hagia Sophia stands for the Azure subscription.
- `docs/CONSTANTINOPLE-CATALOGUE.md` says what each building is modelled on.
- **Added**: every connection says which field it came from. Unknown ones are
  not guessed.
- **Added**: couriers for recorded API calls and deliveries. Pause and the
  system's reduced motion setting stop them.
- **Added**: "system namespaces" shows a cluster's own pods, which were not kept
  before.
- **Changed**: the topology, network and Kubernetes views are under "Classic".
  The page remembers the choice.
- `docs/SHORTCOMINGS.md` counts 33, from 34.

### Known limits that were cheap to lift (2026-12-24)

- **Added**: POSIX ACLs on Azure storage grant what no role does, and `suoid` on
  a user delegation SAS is honoured. Groups match nobody.
- **Added**: a blob copy from another account is pending until its bytes are
  there, and Abort Copy Blob ends it. A restart finishes one that was cut short.
- **Added**: 41 AWS managed policies, from six, with their real versions and
  dates.
- **Changed**: a null in an Azure PATCH removes the field. It was kept as a null,
  and ignored in a site's configuration.
- **Changed**: making a Managed HSM is refused by name. It was stored and did
  nothing.
- **Changed**: what a user delegation SAS makes belongs to a principal and not
  to `$superuser`.
- **Changed**: Copy Blob onto a blob with a finite lease is 412.
- **Fixed**: a second change of a web app's configuration could bring back old
  settings.
- `docs/SHORTCOMINGS.md` counts 34, from 38.

### The GCP tier: Cloud Run, Pub/Sub, Cloud Storage, KMS, OAuth, GKE and IAM (2026-12-24)

- **Added**: Cloud Run services scale between their minimum and maximum, down to
  none, and honour concurrency, CPU and memory limits, timeouts, probes and
  ingress. A tag has a URL. `gcloud run deploy` works.
- **Added**: Cloud Run jobs, with tasks, retries, overrides and sidecars.
- **Added**: Pub/Sub filters, ordering keys, retry policies, retention, seek,
  snapshots, detaching, and ID tokens on a push.
- **Added**: Cloud Storage ACLs, `copyTo`, `rewriteTo` and `moveTo`, lifecycle
  rules, notifications, CORS, holds, retention, soft delete, and signed URLs that
  write.
- **Added**: Cloud KMS symmetric keys, and objects encrypted with them or with a
  key the client sends.
- **Added**: service account impersonation and signing, and workload identity
  federation with OpenID Connect.
- **Added**: GKE workload identity, and a metadata server in Cloud Run and
  function containers.
- **Added**: conditions on GCP bindings are evaluated, and 28 predefined roles.
- **Changed**: with `--enforce-iam` a Cloud Run or function URL needs an ID token
  of somebody who may invoke it, and an object's own URL
  (`/{bucket}/{object}`) without a credential is a request from nobody.
- **Changed**: a new bucket carries Google's own default bindings, and the basic
  roles reach it through them.
- **Fixed**: a role granted on one service account applied to the whole project.
- **Fixed**: a signed URL read an object its account may not read.
- **Fixed**: `publicAccessPrevention` prevented nothing.
- **Fixed**: `ifGenerationMatch` and the other preconditions were ignored, so a
  write that must only create overwrote.
- **Fixed**: changing or disabling a service account deleted its keys.
- **Fixed**: a push message was lost after three failures.
- **Fixed**: `gcloud storage rm -r` removed nothing.
- `docs/SHORTCOMINGS.md` counts 38, from 55. Nothing is deferred.

### SQS, and what S3, Lambda, CloudWatch Logs and EKS still owed (2026-12-23)

- **Added**: SQS standard queues, with dead-letter queues, long polling and
  queue policies.
- **Added**: Lambda asynchronous invocations wait in a queue, are retried twice
  and go to a dead-letter queue or a destination.
- **Added**: event source mappings filter, bisect, report failed items, wait for
  a window, run in lanes and have an on-failure destination.
- **Added**: `%regex%` and wildcard selectors in CloudWatch Logs filter patterns.
- **Added**: S3 CORS, websites, event notifications, access logs, Object Lock,
  replication, requester pays and evaluated ACLs. Seven of these had answered
  200 and kept nothing.
- **Added**: EKS add-ons, Fargate profiles, node labels and taints, cluster
  settings and updates.
- **Added**: 13 condition keys: `aws:SourceArn`, `aws:SourceAccount` and eleven
  of S3's.
- **Changed**: a failing batch blocks its shard, as in AWS, until a retry limit
  or an age on the mapping ends it. It was skipped after three attempts.
- **Changed**: a part of a multipart upload under 5 MiB that is not the last is
  refused.
- **Fixed**: `DryRun` ran the function.
- **Fixed**: two calls to one function at the same moment crashed its container.
- **Fixed**: `force_destroy` never ended on a key with a plus sign, and a
  listing over 1,000 names had no next page.
- **Fixed**: S3 reads ignored `If-Match`, `If-None-Match` and the two dates.
- **Fixed**: a function whose role changed kept the old role's credentials, and
  a published version ran without its layers.
- `docs/SHORTCOMINGS.md` counts 55, from 63. S3, Lambda, CloudWatch Logs and
  EKS are closed.

### `nimbus run`, conditions on Azure role assignments (2026-12-23)

- **Added**: `nimbus run -- terraform apply` marks a command as one run in the
  timeline, with its name and exit status.
- **Added**: conditions on Azure role assignments are evaluated: for blobs, for
  queues, and for who may assign which roles to whom. Until now a grant with a
  condition was refused. A condition that cannot be read is refused when the
  assignment is written.
- **Added**: the built-in role Role Based Access Control Administrator.
- **Added**: `nimbus can` and the inspector say what a condition comes to, and
  UNKNOWN, with the attribute, when only a request could tell.
- **Fixed**: a role assignment could be given another role or principal by
  writing over it. It is 400 `RoleAssignmentUpdateNotPermitted`, as in Azure.
- **Fixed**: copying a blob's tags needs permission to read them on the source
  and to write them on the copy, for a role and for a SAS.
- **Fixed**: a role assignment is no longer listed as a resource of its group.
  One made outside Terraform held `terraform destroy` for ever.
- **Fixed**: the visualizer drew empty tabs named `azure-http` and `aws-tls`.
- **Docs**: why Python's `BlobClient.from_blob_url` writes to the wrong blob
  here, and what to use.
- `docs/SHORTCOMINGS.md` counts 63, from 64.

### Event Grid namespaces, and the messaging services behind its destinations (2026-12-23)

- **Added**: Service Bus queues, topics and subscriptions over AMQP 1.0, on
  port 5671 (`--azure-amqp-port`) and over WebSockets.
- **Added**: Event Hubs, with partitions, consumer groups and retention.
- **Added**: Relay hybrid connections, for WebSockets and HTTP requests.
- **Added**: Event Grid namespaces: topics, pull and push delivery, and an
  MQTT 3.1.1 and 5.0 broker on port 8883 (`--azure-mqtt-port`).
- **Added**: Service Bus, Event Hubs, hybrid connection, namespace topic and
  Azure Monitor alert destinations for Event Grid subscriptions. An action
  group's email, text message or call is never sent; the activity feed says so.
- **Added**: Event Grid deliveries and dead letters with a managed identity,
  and custom delivery headers, which were accepted and never sent.
- **Fixed**: a container that dies while Nimbus waits for it fails at once and
  is named, with its exit code and last lines. A dead k3s used to be waited on
  for five minutes.
- **Fixed**: whole numbers past 2^53 in an Event Grid event lost digits.
- **Fixed**: a webhook subscribed under a topic or a domain showed its URL,
  secret included, and was delivered nowhere. A topic's `publicNetworkAccess`
  and `inboundIpRules` decide now.
- **Fixed**: azurerm crashed on an Event Hubs namespace and could not create a
  Relay one.
- `docs/SHORTCOMINGS.md` counts 64, from 67. Event Grid is closed.

### Four loose ends: queues, badges, help, README (2026-12-22)

- **Added**: Update Message on a storage queue: a new visibility timeout, a
  new text and a new pop receipt.
- **Added**: Get and Set Queue ACL, and a queue SAS naming a stored policy.
- **Added**: List Queues in pages, and with `include=metadata`.
- **Added**: badges in the visualizer for Event Grid, Traffic Manager, API
  Management, locks, management groups, diagnostic settings and storage
  lifecycle policies.
- **Fixed**: Set Queue Metadata changed nothing, so an
  `azurerm_storage_queue` with `storage_account_name` never planned clean
  after a metadata change. On a missing queue it made one.
- **Fixed**: a message put with `messagettl=-1` was gone at once.
- **Changed**: what Azure refuses on a queue is refused: a bad name, a
  message over 64 KiB, times and counts outside the limits, and creating a
  queue again with other metadata (409).
- **Fixed**: `nimbus help` lists `gcp install-auth-plugin`.
- **Fixed**: the README said a temporary AWS key that matches no role is the
  account root. It has no permissions.

### A light documentation pass (2026-12-22)

- **Changed**: documentation only. README, CLAUDE.md and the pages under
  `docs/` were read against the code, and what had expired was corrected or
  dated. Wrong claims worth keeping are in the last section of
  `docs/LIMITATIONS.md`.
- `docs/SHORTCOMINGS.md` still counts 67. One finding was swapped: a note
  already fixed went out, and a k3s restart fault seen in CI came in.

### The blob change feed, point-in-time restore, and az's Graph reads (2026-12-22)

- **Added**: the blob change feed. `changeFeed.enabled` keeps a log of every
  change to a blob in `$blobchangefeed`, which the Python and JavaScript
  change feed clients read. `retentionInDays` deletes what is older.
- **Added**: point-in-time restore for block blobs: `restorePolicy`, `az
  storage blob restore` and `azurerm_storage_account`'s `restore_policy`.
- **Fixed**: `az keyvault create --enable-rbac-authorization false` failed.
  Nimbus answers the Microsoft Graph reads az makes to find the caller's
  object id.
- Event Grid namespaces, and Service Bus, Event Hubs, Hybrid Connection and
  Monitor alert destinations, are still refused by name.

### The rest of the Azure work, grouped (2026-12-20)

- **Added**: storage lifecycle management policies run: tiering and deletion
  of blobs, snapshots and versions by age, prefix, blob type and index tags.
- **Added**: Get and Set Table ACL, and a table SAS naming a stored policy.
- **Added**: a SAS's `rscc`, `rscd`, `rsce`, `rscl` and `rsct` override the
  response headers of a blob or file read.
- **Added**: blob soft delete on an account with a hierarchical namespace,
  with directory delete, deleted-path listing and Undelete Path.
- **Added**: Container Apps revision restart, activate and deactivate; TCP
  ingress on the exposed port; `tcp`, `cpu`, `memory` and `azure-blob` scale
  rules are evaluated.
- **Added**: a Key Vault in access policy mode is judged by its access
  policies under `--enforce-iam`.
- **Changed**: ARM refuses a token issued for another resource
  (`InvalidAuthenticationTokenAudience`, 401), and Key Vault answers one with
  its challenge.
- **Changed**: a premium account holds only its own blob types (409
  `InvalidBlobType`).
- **Changed**: an Event Grid namespace and everything under it is refused by
  name instead of being stored.
- **Fixed**: `azurerm_storage_table` could not be created: Create Table and
  Insert Entity honour `Prefer: return-no-content`.
- The change feed, point-in-time restore, condition languages on Azure and
  GCP grants, and Event Grid namespaces with MQTT and pull delivery remain,
  split out as jobs of their own.

### Azure Storage keeps what is deleted and what is replaced

- **Added**: soft delete for blobs, containers and file shares, with undelete
  and restore from the data plane and, for shares, from ARM.
- **Added**: blob versioning. Earlier versions are listed, read, copied,
  tiered, tagged and deleted with `versionid`, and a SAS can be for one version
  (`sr=bv`).
- **Added**: last access time tracking.
- **Changed**: a deleted file share is kept for 7 days unless the account says
  otherwise, as in Azure.
- **Fixed**: listing blobs and containers ignored `maxresults`, `marker` and
  most of `include`, and showed blobs that had only staged blocks.
- **Fixed**: queues and tables made with `az storage queue create`, `az storage
  table create` or an SDK were not in ARM.
- **Fixed**: an `azurerm_storage_account` with `share_properties` planned a
  change for ever.
- The change feed and point-in-time restore are still refused by name; blob
  soft delete on a hierarchical namespace followed on 2026-12-20.

### Container Apps scale, and have system logs

- **Added**: container apps scale with HTTP, `azure-queue` and `cron` rules,
  on Azure's numbers, up to 8 replicas and down to none. The next request
  starts an app again.
- **Changed**: an app with no `minReplicas` loses its container after five
  minutes without a request, as in Azure. Set `minReplicas` to 1 to keep it.
- **Added**: `az containerapp logs show --type system`, `az containerapp env
  logs show`, both with `--follow`, and the table `ContainerAppSystemLogs_CL`.
- **Fixed**: an app with no ingress failed after five minutes. `stop` and
  `start` did nothing. Only one replica's output reached Log Analytics. A
  failed app's containers outlived Nimbus. `minReplicas` above `maxReplicas`
  was accepted. `az containerapp revision list` was empty.
- **Fixed**: `az storage container-rm list` left out containers made by
  `az storage container create` or an SDK.

### Azure Files over REST

- **Added**: the File service at `{account}.file...`: shares, directories,
  files, ranges, snapshots, leases, quotas, tiers, stored access policies,
  copies and renames. `azurerm_storage_share`, `_share_directory` and
  `_share_file`, `az storage share`, `file`, `directory` and `share-rm`, and
  the file-share SDKs work. It had answered 501.
- **Added**: every SAS for files and shares, bearer tokens with
  `x-ms-file-request-intent: backup`, and the nine Storage File roles.
- **Changed**: an ARM file share with NFS, root squash or provisioned
  throughput is 400 instead of stored and ignored. There is no SMB or NFS
  server, so no share can be mounted.

### Azure Data Lake Storage, copies between accounts, and locks

- **Added**: the Data Lake Storage endpoint, `{account}.dfs...`. Filesystems,
  files, append and flush on any storage account; with `is_hns_enabled`, real
  directories, renames, recursive delete, owners and POSIX ACLs. The datalake
  SDKs, `az storage fs` and the `azurerm_storage_data_lake_gen2_*` resources
  work. ACLs are kept and never grant.
- **Changed**: on an account with `is_hns_enabled` the blob endpoint lists
  directories, refuses page blobs and any delimiter but `/`, and deletes a
  directory only when it is empty.
- **Added**: Copy Blob from another account of the same Nimbus, Copy Blob From
  URL, Put Blob From URL, and Put Block, Put Page and Append Block From URL.
- **Changed**: Azure management locks are enforced. A `CanNotDelete` or
  `ReadOnly` lock answers 409 `ScopeLocked`, below its scope too, and a group
  holding a locked resource is not deleted at all.
- **Fixed**: `az lock delete` exited 1 and `azurerm_management_lock` could not
  be destroyed.
- **Fixed**: a blob's content encoding, language and disposition survive a
  restart, and the first two are returned.
- **Fixed**: two writes to Azure storage inside one tick of the clock shared an
  ETag, which Windows showed.

### Policies that limit, and grants that cannot be checked

- **Changed**: a bearer token on Azure blobs, queues and tables must be a
  current one for Storage, and under `--enforce-iam` a role has to allow the
  operation. Any text had been accepted. `--auth-mode login` therefore needs
  a role such as Storage Blob Data Contributor under that flag.
- **Changed**: `allowSharedKeyAccess: false` and `allowBlobPublicAccess:
  false` on a storage account are enforced.
- **Changed**: a conditional Azure role assignment or GCP binding no longer
  grants by itself; its condition is not evaluated.
- **Added**: AWS permissions boundaries, session policies, policy variables,
  the tag condition keys with `ForAllValues:`/`ForAnyValue:`, and session
  tags. The first three had been ignored in silence.
- **Changed**: an S3 ACL that grants anything is 400
  `AccessControlListNotSupported`. It had been stored and never evaluated.
- **Fixed**: the tags a launch gives its volumes no longer land on the EC2
  instance.

### Azure settings and queries that answered success and did nothing

- **Changed**: turning on blob or container soft delete, versioning, change
  feed, point-in-time restore or last-access tracking is 400, naming the
  setting. Nimbus has never implemented them and answered 200. Leaving them
  off works as before. `?versionid=` and undelete are 400 as well; a DELETE
  with a version id had deleted the live blob.
- **Fixed**: table `$filter` understands the whole grammar instead of `eq`
  and `and`, and refuses what it cannot read. Property types, `$top` with
  paging, `$select` and the filter on a list of tables work too.
- **Fixed**: any bearer token made Nimbus ignore the SAS in the URL beside
  it. The SAS is judged now, and one bound to a user (`sduoid`, `skdutid`)
  or vouched for by its key's owner (`saoid`) is checked.
- **Changed**: a key rotation policy under Azure's minimums (seven days, and
  28 days of validity) is 400.
- **Added**: the three snapshot rules of a page blob in a Premium account.

### Documentation: unbuilt work is no longer filed as a limit

- Sixteen of the 48 Known limits moved to deferred work, because they could
  be built offline when a design needs them. Nothing was built; the total
  stays 75, now 39 deferred, 32 Known limits and 4 findings.
- Six of them had a recorded reason that was false. Two matter in use:
  under `--enforce-iam` an Entra bearer token with no role can read, write
  and delete Azure blobs, and a table `$filter` with `or` returns nothing.
- Also written down: an IAM role's permissions boundary and an
  `AssumeRole` session policy are ignored in silence.

### ARM requests that did nothing and answered success

- **Fixed**: `az resource show|update|tag|create|delete|invoke-action -n X
  --resource-type NS/type`, and `az lock` on a resource named that way, work
  on every top-level type. They had sent a double slash that Nimbus read as
  a list, so a delete exited 0 and left the resource.
- **Changed**: any other empty segment in an ARM path is 400, and a PUT,
  PATCH or DELETE on a list or read-only path is 405; both had answered 200
  or stored something nobody named.

### Event Grid domains, Microsoft Entra publishing, and the clients' statuses

- **Domains** have an endpoint and keys and are published to like a custom
  topic; each event names its domain topic and reaches that topic's
  subscriptions and the domain-scope ones, on all four subscription paths.
  A domain topic is created by its first subscription and removed with its
  last, as the domain's flags say.
- **Microsoft Entra publishing** to a topic or domain: a token for Event
  Grid is accepted, and under `--enforce-iam` it needs EventGrid Data
  Sender. `disableLocalAuth` now means Entra only.
- **Fixed**: re-running `az eventgrid topic|domain|domain topic create` and
  the first `az eventgrid partner registration create` failed on the
  status; a JSON `null` request body crashed an ARM write.

### Restart tests under load, and the two faults they hid

- **Fixed**: every memory-only Nimbus on one machine shared one temporary
  directory for Cloud Function code and the AKS, EKS and GKE webhook files,
  so two of them deploying the same function name overwrote each other.
  Each process and server now has its own, removed when it stops.
- **Fixed**: an async web app or function app deployment could start the
  site after a stop that landed while it was starting. It now starts from
  what is saved when its turn comes.
- **Changed**: a service or function start that loses its port to another
  process tries up to five ports, not two.
- **Closed**: the five restart and readiness tests that failed under load
  pass 6600 of 6600, three times over.

### A stop during a start leaves what the stop asked for

- **Fixed**: a web app or function app stopped while a restart was starting
  could end `Stopped` and `Creating` with no container, for good -- 70 of
  400 runs under load. The restart's late re-mark now writes only while it
  is still the newest change.
- **Fixed**: two EC2 or GCE instance verbs asked back to back (a stop then a
  start, say) could end in the state of the FIRST -- 394 and 544 of 800 runs
  under load. The newest verb decides; an older GCE verb's operation still
  finishes DONE.

### Event Grid custom topics publish, and advanced filters decide

- **Custom topics**: the endpoint carries Nimbus's port and gets a
  certificate; POST `/api/events` with the topic's key or a SAS token, in
  Event Grid, CloudEvents or a mapped custom schema, and the events reach
  the topic's subscriptions. `disableLocalAuth` is honoured and
  `regenerateKey` works.
- **Advanced filters**: all eighteen operators, on every source.
- **Fixed**: subscriptions under a topic, a domain or a domain topic went
  through unchecked; a topic subscription is now checked like any other,
  and domain, partner-topic and namespace-topic subscriptions are refused.

### Event Grid delivers to webhooks and Azure Functions, and retries and dead-letters

- **Webhooks** on hostnames Nimbus serves, with the validation handshake
  at create for both schemas; anything off the machine is refused.
  `getFullUrl` answers the URL, which a read hides.
- **Azure Functions**: the event goes to the Functions host's Event Grid
  endpoint with its `eventgrid_extension` key, read from (or created into)
  the host's own secrets blob; `host/default/listkeys` is served from it.
- **Retries and dead-lettering** on Microsoft's schedule and retry policy,
  with dead-letter blobs in Microsoft's path and shape, persisted under
  `--persist`.
- **Fixed**: `az eventgrid event-subscription update` (unwrapped body,
  201) and `az ... show` on a subscription azurerm made (empty
  `expirationTimeUtc`).

### Event Grid delivers storage blob events and resource events

- **Blob events**: `BlobCreated` on Put Blob, Put Block List and Copy
  Blob, `BlobDeleted` when a base blob is deleted, `BlobTierChanged` when
  Set Blob Tier changes a base blob's tier, delivered to a storage queue
  from a subscription on the storage account or under its
  `Microsoft.Storage.StorageAccounts` system topic. Block, page and append
  writes, metadata, snapshots and leases raise nothing;
  `AsyncOperationInitiated` never fires.
- **Resource events**: `ResourceWrite`, `Delete` and `Action` `Success` or
  `Failure` for client ARM writes and a deployment's writes, delivered from
  a subscription on the resource group or the subscription, or under their
  system topics. GETs, the data plane and Nimbus's own bookkeeping raise
  nothing; a 4xx or 5xx is `Failure` (Nimbus's reading).

### Event Grid delivers Key Vault events, and a key's Notify fires

- **Key Vault reports Microsoft's events**: new versions, near expiry
  (thirty days out for secrets and certificates, at the rotation policy's
  `Notify` for keys) and expired, for the current version, once each and
  persisted across a restart. Access-policy changes are reported too.
- **Event Grid delivers them to a storage queue**, from a subscription on
  the vault or under its system topic, filtered by event type and subject,
  in either schema. A queue-triggered function then runs Microsoft's
  secret-rotation pattern offline, measured live.
- **Everything else is refused at create, by name**: other destinations,
  other sources, advanced filters, dead-lettering. They were accepted and
  did nothing.
- **azurerm's permanent `subject_filter` diff on an event subscription is
  gone**, and a certificate DELETE answers with its `recoveryId`.
- **`EmailContacts` is email, not an Event Grid event**, so it is a Known
  limit now rather than deferred work.

### Table `$batch`, and Key Vault readers get a snapshot

- **Storage tables serve `$batch`**, the entity group transaction, so the
  Table SDK's `submit_transaction` works: a changeset is applied
  atomically and rolled back if a part fails, which answers 400 naming its
  zero-based index. Each part is authorized for a SAS as a single request
  would be. Measured with azure-data-tables 12.7.0.
- **Key Vault no longer hands a reader the stored key, secret or issuer.**
  A concurrent update could change a version being serialised; the
  accessors and the delete, recover and rotate mutators return copies, and
  `snapshot_test.go` asserts it under `-race`.
- **Recorded, not fixed:** a certificate delete's response carries
  `recoveryId: null`. It predates this change.

### CI keeps the evidence a failure asks for

- **Every job that runs Docker dumps `docker ps -a` and each Nimbus
  container's log when it fails** -- fourteen jobs; the other fourteen
  start no container. Nothing is dumped on a green run.
- **It exists because a failure could not be diagnosed at all.** A k3s
  agent did not join inside its deadline on 2026-12-16; the refusal names
  `docker logs <container>` and the runner was gone by the time anyone
  read it, so the evidence the message asked for was exactly what CI
  discarded.
- **One label filter, a file not a pipe, and both ends of the log.** Every
  Nimbus container carries `nimbus.role`, and docker ANDs repeated label
  filters, so one filter is both sufficient and necessary. `docker logs |
  head` dies of SIGPIPE under pipefail. The bound is the first 120 and
  last 400 lines, about 80 KB for a k3s pair: measured, a k3s server
  writes 792 lines in 105 seconds, and a startup fault is at the start
  where the giving-up is at the end.
- **Proven on a throwaway branch**, with one step forced to fail: the step
  fired and printed the instance container's whole boot log. A green run
  skips it, so main's CI cannot show that it works.

### Blob leases through a SAS, and the container operations only an account SAS may do

- **A blob LEASE is classifiable for a SAS.** It was unclassifiable, so
  `PUT /{container}/{blob}?comp=lease` was refused to every token --
  measured under an `az`-minted container SAS carrying `rwdlc`. It failed
  closed, which is the right direction, and a token should be able to
  lease.
- **The letters are per lease ACTION**, which neither earlier reading of
  the question got right. `w` permits every action and `d` additionally
  permits BREAK, which three Microsoft sources agree on once read
  carefully. A flat "wd" lets a delete-only token ACQUIRE, which no page
  grants -- and that is what `lease container` carried from the day it
  was first classified until now, an over-grant this project introduced.
- **Five container operations are refused to a service SAS.** Create,
  delete, set metadata, read properties and read metadata each say
  "supports authorization using an account SAS only" on its own page; a
  service SAS could do all five, measured. List Blobs is untouched,
  because its own page says it supports all three kinds of SAS.
- **Put Block and Put Block List take `c` or `w` and not `a`.** The `a`
  was carried on the strength of a claim no Microsoft page makes, and an
  `sp=a` token uploaded a block with 201.
- **The container ACL is read as container properties**, Nimbus's choice:
  it is in neither SAS table and has no SAS section on either of its own
  pages, so there is no sourced letter for it at all.

### docs/SHORTCOMINGS.md: everything that is wrong, counted

- **One page, three categories, 77 entries at the time** (74 once the SAS
  findings above closed). 24 pieces of deferred work, 45 Known limits and
  8 findings reported and not fixed. The three
  numbers measure different kinds of thing and adding them gives a size,
  not a score; the page says so, and says how each was counted.
- **It indexes rather than restates.** `LIMITATIONS.md` answers "cannot",
  ROADMAP's Known limits answer "chose not to", and about five entries
  are the same fact read both ways. A third copy of either would drift --
  the failure this repository keeps finding in itself -- so each entry is
  one line and a pointer.
- **The new content is the reopening condition.** Grepped 2026-12-16, not
  one of the 45 Known limits states what would reopen it. Each is now
  DERIVED from that entry's own stated reason: where the reason is "no
  Microsoft page gives the number", the condition is a page giving the
  number. None is invented and none is a promise. Each also carries a
  one-word blocker from a fixed vocabulary -- evidence, ground rule, no
  client, architecture, by design, client bug, curation, scope, shipped
  -- which is the page's own analysis rather than anything ROADMAP says.
- **Guarded.** `TestTheShortcomingsPageCountsWhatTheRoadmapHolds` checks
  the stated count against ROADMAP's own section, by the same
  bullet-counting rule the head-count guard uses so the two cannot
  disagree about what an entry is; that every Known limit carries a
  reopening condition; that the three categories are present; and that
  the page still points at both files it indexes. Seven injections, all
  biting. Two are worth keeping: the marker is counted over collapsed
  whitespace, because the first version reported 38 of 45 for seven rows
  that were present and merely wrapped; and the pointer check is the
  weakest assertion there, which its comment states -- removing ONE of
  several links does not bite, removing every mention does.
- **Category 3 found its own eighth member.** CLAUDE.md's GCE
  verb-permissions note ended "Still unfixed and recorded" about two
  permission names that had been fixed on 2026-12-11, one day after the
  note was written. Corrected in its own commit, kept as a quotation
  inside the correction, and listed on the page because the genre is the
  point: nothing reads prose.

### Storage: an account SAS works on the queue and table services

- **Every account SAS on queue and table was refused, and the blob control
  is what made it findable.** Measured live with az 2.90.0 on 2026-12-16:
  `az storage account generate-sas --permissions rl --services q
  --resource-types sco` produced a token that answered 403
  `AuthenticationFailed` naming `Layout queue/2015-04-05` on all eight
  calls tried, while the identical token shape with `ss=b` answered 200 on
  blob. In `parseSAS` the arm `case svc == ServiceQueue ||
  ServiceTable` sat above `case hasAcct`, so such a token never reached
  the account branch -- and that arm's own comment claimed the account
  case was "above" it when only the both-fields refusal is, which is why
  the bug survived being read.
- **Reordering the switch would have fixed none of the other three.**
  `sasForbidden` expressed Microsoft's "a service SAS can't grant access
  to" list as a permission set no token can hold, and `checkPermission`
  refused it without regard to the token's KIND -- so an account SAS,
  which may perform every operation on that list, was refused by a
  message reading "Use an account SAS". Every queue and table operation
  carried resource type `'c'`, never exercised because `checkScope` reads
  the level only for an account SAS. And Get and Set Service Properties
  were unclassifiable on both services, so the document Nimbus serves for
  all four was reachable by no SAS at all.
- **The letters and resource types are Microsoft's own, per operation.**
  From the tables on `create-account-sas`, fetched 2026-12-16. The row a
  guess gets wrong: "Query Tables | Table (t) | Container (c) | List (l)"
  -- container level, where List Queues and List Containers are both
  service level. `sasOp` gained `serviceCannot`, which decides by the
  token's kind rather than by its letters; a user delegation SAS counts as
  a service SAS there, since the page reads "All of the operations
  available via a service or user delegation SAS are also available via an
  account SAS".
- **Service properties are a documented conflict, resolved and stated.**
  `Get Queue Service Properties` says only "Only the storage account owner
  may call this operation" and has no SAS section; `create-account-sas`
  tabulates it as Service (s), Read (r). The queue page carries one
  sentence where the blob page carries a full Authorization section, so it
  is read as stale and the page about the account SAS wins -- which is
  what the blob classifier already did with the same two sources.
- **Two more from the same sweep.** Create Container took `c` alone where
  the row reads "Create(c) or Write (w)", so `--permissions w` was refused
  "create container needs c (create)"; Create Queue and Create Table had
  it too. Lease Container was unclassifiable, so it was refused to every
  SAS including the account one that may perform it.
- **Controls unchanged**, proven live: a blob service SAS still cannot
  lease a container (403, naming it), `ss=b` on the queue endpoint is
  `AuthorizationServiceMismatch`, each of `srt=s`, `srt=c` and `srt=o`
  refuses the two levels that are not its own, and put, get, snapshot,
  list and delete through a container SAS are what they were.

### Storage: x-ms-tags is honoured by every write Microsoft lists it for

- **Put Blob and Put Block List accepted the header with 201 and
  discarded it.** Measured on Windows against a live server, 2026-12-16:
  a `PUT` carrying `x-ms-tags: dept=eng&tier=gold` under a `sp=rwt` SAS
  answered 201 and `GET ?comp=tags` then returned an empty TagSet. `az
  storage blob upload --tags dept=eng tier=gold` exited 0 the same way.
  The tag STORE was never at fault -- `PUT ?comp=tags` answered 204 and
  round-tripped -- so this was accepted-and-inert: a client whose own
  configuration asked for tags is told the write succeeded and gets none.
- **Microsoft lists the header for five operations**, read 2026-12-16:
  Put Blob, Put Block List, Put Blob From URL, Copy Blob and Copy Blob
  From URL. It is absent from Append Block and from Set Blob Tags itself,
  which takes an XML body. Of those five Nimbus serves three; the two From
  URL operations are refused BY NAME, so they could never drop anything
  silently. Copy Blob already honoured it; the other two now do, through
  one shared `requestTags` helper so a tag set one operation takes and
  another refuses cannot arise.
- **Setting tags on a write needs the `t` permission.** Put Blob's
  Authorization section: "If a request specifies tags with the
  `x-ms-tags` request header, the caller must meet the authorization
  requirements of the Set Blob Tags operation." It is the `x-ms-if-tags`
  rule from the other side, decided from the request rather than the
  operation. Without it `t` would be needed to set tags through
  `?comp=tags` and not needed to set the same tags through the upload
  beside it.
- **Every caller parses BEFORE it writes**, and for Put Block List that
  is load-bearing: `CommitBlocks` mutates the blob in place, so an
  injection moving the parse after it fails with "a refused commit wrote
  the content anyway".
- **`parseQueryTags`'s comment denied a limit that exists.** It said
  Microsoft "documents no separate limits"; the pages document a size
  limit and disagree about it by a factor of eight (2kb / 2 KiB / 2
  kilobits). It is still not enforced -- guessing wrong would refuse a set
  real Azure accepts -- and the reason is now written down, with the
  limit under Known limits in the roadmap.
- **az's `--debug` does not log data-plane request headers**, so whether
  az sent the header could not be read from the client at all. The fix's
  own live pass is what establishes that it does.

### The end-to-end test, Windows leg

- **The Windows half of the 2026-12-16 end-to-end run passed**, against
  az 2.92.0, aws-cli 2.40.0 and Docker Desktop 4.99.0 where the Mac had
  2.90.0, 1.40.33 and 4.98.0. NovaBank `us-a`: 40 applied, plan clean,
  `--persist` restart, plan clean, 40 destroyed, no containers left.
  `aws-serverless` and `gcp-run-pubsub` both applied, answered for real
  and destroyed. Offline judged on Nimbus's own sockets: 26,326 samples,
  every peer loopback, zero UDP, nothing on 53/80/443.
- **`-race` did not run**: it needs cgo and there is no gcc on this
  machine. Expected on Windows; CI's Linux leg covers it.
- **One defect is OPEN.** An account SAS is refused on the queue and
  table services, because `sas.go`'s queue/table case precedes the
  `hasAcct` case while its comment claims the account case is above it.
  The same token shape works on blob. Not fixed; recorded in
  `docs/ROADMAP.md`.
- **Three live checks could not be run, client-side.** az 2.92.0 cannot
  mint a queue service SAS, a table service SAS or a directory SAS
  against a hostname with no `.core.` in it, and has no `az storage blob
  tag` subgroup or blob `filter` command, which 2.90.0 had. Those layouts
  remain covered by the unit tests carrying real az-minted fixtures.


### Azure web sites: a site reports its SKU whatever shape the plan reference takes

- **`az functionapp show` crashed with `KeyError: 'sku'`.** Found by an
  end-to-end test run, not by a unit test. az 2.90.0's
  `is_flex_functionapp` reads `app["properties"]["sku"]` with no default
  once `serverFarmId` is set, and the field was absent.
- **The cause is two shapes from one client.** `az functionapp create
  --plan P` sends `"serverFarmId": "P"` -- the bare name -- while `az
  webapp create --plan P` sends the full ARM id for the same plan.
  `sitePlan` looked the reference up verbatim in a store keyed by full
  lowercased ARM id, so the bare name missed and `setSiteSku` returned
  early. A bare name now resolves against the site's own resource group,
  which is the only place a plan named without a scope can be.
- **The web app was the oracle**, and not because its body carried
  anything extra: it worked because az happened to send the other shape.
- `serverFarmId` is still echoed as the client sent it. az only checks it
  for `None`, and azurerm sends a full id, so normalising it would change
  a value clients read for no measured gain.

### Storage: the directory service SAS (sr=d)

- **A directory SAS is enforced.** `sr=d` was refused by name until now,
  and it was the last SAS shape left.
- **It is not an ADLS Gen2 feature**, which is how it had been carried in
  the roadmap for several milestones. Microsoft's `sr` table says nothing
  about a hierarchical namespace in the `d` row, and a real token from
  `az storage fs directory generate-sas` verifies against the **ordinary
  blob string-to-sign** with the canonical resource
  `/blob/{account}/{container}/{dirpath}`, no trailing slash, and `sdd`
  **not** among the signed fields -- reproduced offline from the account
  key. So it is a prefix-scoped container SAS.
- **`sdd` is unsigned and does not need to be trusted**, because it is an
  input to the signed string: the directory is reconstructed as the first
  `sdd` segments of the path the request addresses, so a tampered depth
  builds a different canonical resource and fails the signature. There is
  no prefix matching, and the boundary between `d1/d2` and a sibling
  `d1/d2x` is structural rather than a trailing-slash convention.
- **What the signature cannot decide is refused by name**: a path with
  fewer segments than the depth, an absent `sdd` (blamed on its absence
  rather than its format), a non-integer or negative one, and a service
  version below 2020-02-10.
- **A listing takes its directory from the `prefix` parameter**, because a
  container-level request carries no blob. Microsoft documents no
  blob-endpoint directory listing, so this is Nimbus's choice; an absent
  or too-shallow prefix is refused by name, except at depth 0, where the
  root is the directory the token names.
- **The permission letters come from Microsoft's Resource column**, and
  `az` independently agrees by refusing the others client-side: a
  directory SAS may carry `r a c w d l m e o p` and not `x y t f i`, so
  the tag operations and Find Blobs by Tags are refused at directory
  scope.
- **A blob named exactly like the directory is reachable**, stated rather
  than refused: its path reconstructs to the signed resource, so the
  signature already says yes for the exact path its holder signed for.
- **The ADLS endpoint itself is not served**, recorded as a Known limit:
  `{account}.dfs.{suffix}` maps to no storage service and answers
  `InvalidResourceType`, so a directory SAS can only arrive on the blob
  endpoint -- which is not where the clients that mint one send it.

### Storage: the queue and table service SAS

- **A queue or table service SAS is enforced.** Both were refused
  wholesale, and the refusal was MISLEADING: a real token for either
  carries **no `sr` at all**, so Nimbus answered "SAS token has neither a
  signed resource (sr) nor account fields (ss/srt)" — blaming a field the
  token is not supposed to have, with the gate that names the real reason
  never reached.
- **The layouts were settled by oracle before anything was built**,
  reproducing each real signature offline from the account key. Two
  independent clients at two different service versions agree on each:
  queue is 8 fields (`sp|st|se|/queue/{account}/{queue}|si|sip|spr|sv`),
  table is 12 (the same eight plus `spk|srk|epk|erk`, present even when
  unset), neither with a trailing newline and neither carrying the
  `sr`/`sst`/`ses` fields or the five response-header overrides the blob
  layout has.
- **The permission letters are per service and share nothing**, because
  the same letter means different things: `p` is Process on a queue and
  Permissions on a blob, `r` is Query on a table and Read on a blob. A peek
  is `r` and a get is `p`, separated by one query parameter.
- **Microsoft's "can't grant access to" list is enforced**: no creating,
  deleting or listing a queue or table, no clearing a queue and no writing
  its metadata, whatever letters the token carries.
- **Table key ranges are enforced both ways.** A named entity outside
  `spk`/`srk`/`epk`/`erk` is refused; a query answers 200 with only the
  in-range rows, which is what Microsoft describes and the half that is
  easy to skip and silently wrong.
- **`si` is refused by name** on queue and table: Nimbus serves no ACL for
  either, so a stored access policy could never have been created for a
  token to name.
- **The file service has no SAS**, recorded as a Known limit: Nimbus serves
  its properties document and answers 501 for every other file operation,
  so there is nothing for a token to authorize.
- **`sr=d` remains refused by name, and is now measured.** It is not an
  ADLS Gen2 feature — a real directory token verifies against the ordinary
  blob string-to-sign with `sdd` unsigned — so it is a prefix-scoped
  container SAS, split into its own job because "directory" on a flat
  namespace and an unsigned depth are design choices rather than
  transcriptions.

### Blob index: the TagsPredicate parser and Find Blobs by Tags

- **`x-ms-if-tags` and `x-ms-source-if-tags` are evaluated, not refused.**
  All twenty operations Microsoft lists them for now decide on the
  predicate: 412 `ConditionNotMet` when it does not hold, 400
  `InvalidHeaderValue` when it cannot be parsed. They had been refused by
  name since earlier the same day, and ignored outright before that -- an
  upload, a download and a get-properties each carrying a predicate that
  could not possibly hold all SUCCEEDED.
- **Find Blobs by Tags works, on both of its routes.** `GET
  /?comp=blobs&where=` is the account-level URI Microsoft's REST page
  documents; `GET /{container}?restype=container&comp=blobs&where=` is a
  container-level one the page does not mention at all, and which both `az
  storage blob filter -c` and `ContainerClient.find_blobs_by_tags` send.
  Real clients are the spec, so both are served, with real paging
  (`marker`/`NextMarker`, `maxresults` defaulting to and capped at 5,000,
  a value at or below zero refused 400).
- **TWO grammars, because Microsoft documents two.** Verbatim, on the
  find-blobs guide: "There are two additional operators, not equal and
  logical or, that are allowed in the conditional `x-ms-if-tags` header
  for blob operations but do not exist in the `Find Blobs by Tags`
  operation." The header takes `=`, `<>`, `>`, `>=`, `<`, `<=`, `AND` and
  `OR` with parentheses and at most 10 logical operations; the `where`
  parameter takes neither `<>` nor `OR` and adds `@container`. One parser,
  two dialects -- and the filter dialect refuses its two missing operators
  **by name**, because accepting one would make an expression that works
  here fail against real Azure.
- **A tag condition needs the tags permission ON TOP of the operation's
  own letter.** Microsoft: "The caller must have permission to read the
  tags on a blob to use the `x-ms-if-tags` or `x-ms-source-if-tags`
  conditional headers." So a SAS granting `r` reads a blob and is refused
  a tag condition on it, with a refusal that says "also needs t" rather
  than "needs t". The condition's outcome discloses the tags, so without
  this a caller who may not read them could learn them a comparison at a
  time. Find needs `f`, on both routes.
- **Three choices Microsoft states nowhere, and this says which they
  are.** `AND` binds tighter than `OR` (the page gives no precedence at
  all). A comparison against a tag the blob does not carry is false, `<>`
  included. And both error codes are Nimbus's, taken from
  azure-storage-blob's own enum for consistency with what the other
  conditional headers here already answer.
- **A snapshot is judged by its own tags** on a `?snapshot=` request, and
  never appears in a find result, which is what Microsoft says of the
  index.

### Blob storage: tags, tiers, and three families of ignored condition

- **Blob tags work.** `PUT ?comp=tags` answers 204 and `GET ?comp=tags`
  200, with Microsoft's limits enforced (10 tags, keys 1-128 and values
  0-256 characters, the documented character set). Before, the write was
  refused 400 `InvalidUri` "Unsupported blob operation" -- a code naming a
  URI problem rather than tags -- and the READ crashed
  azure-storage-blob with a `DeserializationError`, which is worse than a
  refusal because a client cannot catch what it cannot recognise. Setting
  tags changes neither the ETag nor Last-Modified, which Microsoft states,
  and a snapshot carries the base's tags.
- **Set Blob Tier works, including on a snapshot.** 200, stored and
  reported everywhere a blob is read. What a tier does here is
  bookkeeping -- there is no archive, no rehydration, no latency and no
  cost offline -- which is stated rather than hidden. A snapshot carries
  its own tier, as Microsoft's page allows since REST 2019-12-12, and
  tiering one does not tier the base.
- **Three families of conditional header were being IGNORED, and each is
  honoured now.** Snapshot Blob's four `If-*` headers (measured: a
  snapshot with a deliberately wrong ETag and `IfNotModified` was taken
  anyway), the page-blob sequence-number conditions (`le`, `lt`, `eq`,
  with 412 `SequenceNumberConditionNotMet`), and Copy Blob's four
  `x-ms-source-if-*` headers. Set Sequence Number was accepted and inert
  and now stores `update`, `increment` and `max`.
- **`x-ms-if-tags` is refused by name rather than ignored**, 400
  `UnsupportedHeader`. Evaluating it needs a predicate parser, which is
  split out with its measurement along with Find Blobs by Tags. A refusal
  is something a person can read; an ignored condition is not.
- **Two faults no residual named, found by sweeping the family.** List
  Blobs reported `AccessTier: "Hot"` and the lease state as CONSTANTS, so
  `az storage blob show` said a blob was locked while the listing beside
  it said available, and every blob claimed a tier nobody had set; List
  Containers had the same lease constants. Both listings read the real
  values now, and report `LeaseDuration`, which neither sent. And
  `x-ms-blob-content-length` on a block blob was ignored where Microsoft
  states 400.
- **A copy no longer inherits the source's tags or its tier**, which
  Microsoft states plainly for both; `x-ms-tags` is the only way to give a
  copy any.
- **A SAS reaches the new operations, with the right letters.** The
  classifier fails closed, so until it named them a SAS could not reach
  Set Blob Tier or either tags operation at all. Microsoft's table gives
  the TAGS permission `t` as one letter for both directions -- a token
  holding `rw` cannot touch tags and one holding `t` can do nothing else
  -- and states no letter for Set Blob Tier, so `w` is Nimbus's choice and
  the stricter reading.
- Tags and tiers persist with `--persist`, and a blob with neither writes
  no such key, so a store from before this change loads unchanged.
- **`nimbus env azure --storage-account` printed a connection string the
  shell took apart.** Its semicolons ended the command, so `eval` left the
  variable holding `DefaultEndpointsProtocol=https` and scattered the
  account name, **the account key** and three endpoints into stray shell
  variables -- every `az storage` command afterwards failed to
  authenticate with nothing naming the quoting. Fixed.
- Recorded as Known limits with their measurements rather than queued:
  snapshot soft delete and versioning (a second history beside the
  snapshots that already exist, with no client here waiting on it), and
  the three copy shapes that are already honest -- a same-account copy
  finishing at once, a cross-account one refused by name, and every
  From-URL operation refused by name.

### Azure web sites: a function app stops, and az can create one

- **Stop, start and restart act on a function app.** Code and container
  sites were fixed on 2026-12-12 and function apps were left out by one
  bail-out: measured with az 2.90.0, `az functionapp stop` exited 0 and
  the site read Running with its container Up and its hostname answering
  200, where the same verb on the other two kinds left each Stopped with
  a 403 and no container. Two neighbouring faults came with it -- an
  update provisioned a stopped function app again, so it read Stopped and
  served; and the 403 told a person with a function app to run `az webapp
  start`. Both fixed. A `--persist` restart leaves a stopped app stopped.
- **`az functionapp create` works.** It created nothing before:
  `functionAppStacks` answered an empty list while `webAppStacks` was
  populated, so az refused every runtime client-side with nothing
  reaching the server -- the same shape as `az containerapp env create`
  refusing every region. The listing is derived from the host images
  Nimbus actually has, so it advertises python 3.11 and refuses `node` by
  name rather than accepting a create that would fail after the site
  exists.
- **A restart honours `softRestart` and `synchronous`.** Measured live: a
  plain restart replaces the container and a soft one leaves it
  untouched.
- Recorded as a Known limit with its measurement rather than guessed at:
  a config write cannot clear a field with an explicit null, and no
  client needs it to -- az drops the clear client-side and azurerm clears
  with an empty string, which already works. Microsoft states nothing
  about null or merge semantics. The stale comment claiming az sends
  SiteConfig objects full of nulls is corrected: az 2.90.0 sends none.

### Key Vault: import a key, keep an issuer, renew a certificate

- **`az keyvault key import` works.** `PUT /keys/{name}` answered 501 under a
  comment saying importing meant parsing PEM and PKCS#12. It does not: az
  parses the PEM itself and sends a plain JWK of base64url integers, which the
  standard library assembles. RSA and EC, success 200. Proven with `openssl
  dgst -verify`: a signature the vault made with the imported key verifies
  against the public half of the PEM that was imported. BYOK, `oct`, any
  `*-HSM` type, `P-256K` and an RSA size the create path would not make are
  each refused by name.
- **Certificate issuer records round-trip.** `/certificates/issuers` fell
  through to the certificate handler, so `az keyvault certificate issuer
  create` answered "PUT is not supported" and `issuer list` reported a missing
  certificate named `issuers`; `azurerm_key_vault_certificate_issuer` failed
  the apply. PUT, PATCH, GET, DELETE and LIST now work through both clients,
  with the CA password write-only. Issuing a certificate THROUGH a non-Self
  issuer is still refused: a record is metadata, not a CA.
- **A certificate with an `AutoRenew` lifetime action renews itself**, issuing
  a new version of all three objects on `daysBeforeExpiry` or
  `lifetimePercentage`, swept beside the key rotation sweep. A trigger a
  renewal could never satisfy is refused at create, naming both numbers --
  measured, `daysBeforeExpiry: 400` on a twelve-month certificate renewed six
  times in four seconds.
- Four things became stated Known limits rather than work: vault-managed
  storage accounts (Microsoft deprecated the feature and az dropped the
  command group), `POST /rng` (no az command, no permission row, Managed HSM
  shaped), secret rotation (Key Vault has no endpoint for it -- Azure's own
  tutorial uses Event Grid and a Function) and issuing through a non-Self
  issuer (no CA offline). `Notify` and `EmailContacts` delivery is recorded
  under Intake: both need an Event Grid delivery Nimbus does not have.

### Storage tables are saved as they change

- **A storage table and its entities now survive a `--persist` restart.** No
  table operation saved anything, so a table or an entity written after the
  last blob, container or queue write was lost -- silently, since a restart
  reported an empty table list rather than an error. Measured with az 2.90.0
  on 2026-12-15 with a blob written first as the control: before, `az storage
  table list` came back empty after the restart and `az storage entity show`
  answered `TableNotFound` while the blob survived. Create, delete, insert,
  upsert, merge, patch and entity delete all save now, through
  `Store.SaveTables` -- a sibling of `SaveQueues` that writes no blob content,
  because an entity insert must not rewrite every blob of the account.
- **Set Service Properties is saved too.** The same gap, found in the sweep
  that went looking for the first: logging set to `rwd` with seven days'
  retention read back correctly and was off again after a restart. One handler
  serves that document for all four services, so all four were lost.
- Nothing else in the family had the gap. Every container, blob, lease, copy,
  snapshot and queue handler already saved; the file service has no data plane
  to lose; and a user-delegation key's secret is written when the account is
  created.

### Expired credentials stop working

- **An Azure access token past its `exp` is refused**, 401
  `ExpiredAuthenticationToken`, naming when it expired. One whose window has
  not opened yet is `InvalidAuthenticationToken`. Before this, a token whose
  `exp` claim read December 2016 was accepted and authorized exactly as a
  fresh one did.
- **An AWS temporary credential past its `Expiration` is refused**, 403
  `ExpiredTokenException`, with AWS's own wording. Before this, the key `aws
  sts assume-role` handed back worked for ever -- sent with a wrong secret and
  a garbage session token it still named its role and still listed S3, because
  the whole credential was a function of the role's ARN.
- The AWS deadline rides in the **session token**, where real AWS puts it, and
  is signed, so it cannot be moved. The **access key is unchanged**: `--profile
  rolename`, a role's derived key and surviving a restart all cost nothing.
- Both are refused **before any permission check, with or without
  `--enforce-iam`** -- the same placement a Shared Access Signature's expiry
  and a presigned URL's already had. GCP already behaved this way.
- **Your tools keep working.** `az`, azurerm and botocore all fetch a new
  credential before the old one expires; measured with the token lifetime cut
  to 60 seconds, an 82-second apply never presented a stale one. What stops
  working is a credential pasted into a shell and left there, which is what
  happens in the real cloud too.
- **Two credentials deliberately do not expire**: a Lambda's, because its
  container's environment cannot be rewritten and nothing could refresh it,
  and a container app's log-stream token, which `az` re-fetches every command.
  Both are recorded under Known limits.
- On Key Vault's data plane an expired token gets the usual **401 challenge**
  instead, so the SDKs fetch a token and retry rather than failing.

### Key Vault certificates can be backed up

- **`az keyvault certificate backup` and `restore` work.** The certificate comes
  back with its key, its secret, every version and the same ids. The name must be
  free: purge a deleted certificate first. A backup opens only in the Nimbus that
  made it.
- **A certificate cannot be created over a plain key or secret** of the same
  name. It used to be, and reading that secret then returned the certificate.
- A certificate whose key or secret was deleted on its own cannot be backed up
  until you recover it.
- `nimbus can` answers correctly about certificate backup and restore.

### S3 no longer loses data

- **Copying works.** `aws s3api copy-object`, and `aws s3 cp`, `mv` and `sync`
  between two S3 paths, carry the bytes. They used to write an empty object and
  answer success, and `mv` then deleted the source.
- **An object's tags and ACL are beside it.** Setting tags used to replace the
  content, and deleting them deleted the object.
- **A request Nimbus does not serve is refused by name** and changes nothing,
  on objects and buckets. Legal hold, retention, restore and select are among
  them.
- **`If-Match` and `If-None-Match` are honoured** on writes, copies, completed
  uploads and deletes.
- An upload over 256 MiB in one PUT is refused, where it was cut to 256 MiB. A
  wrong `Content-MD5` is refused. A multipart upload holds the parts you list.
- With `--persist`, keys such as `a` and `a/b` both survive a restart, and so do
  very long ones. Writing `app` no longer removes old versions of `app.v1`.
- A lifecycle rule that filters on a prefix AND a tag or size is refused.
- Tags, `Cache-Control`, `Content-Encoding`, storage class and similar headers
  are kept, so `terraform plan` is empty after an apply that sets them.

**With `--enforce-iam`, a copy needs `s3:GetObject` on its source**, and tags and
ACLs need their own permissions. Terraform reads the tags of every
`aws_s3_object`, so a role that manages one needs `s3:GetObjectTagging` too. A bucket's CORS, website, logging and a few
other settings are still accepted and forgotten: see `docs/ROADMAP.md`.

### Permissions match the providers' documentation

These change what `--enforce-iam` answers. **A policy that worked here may now
be refused**, because it would be refused in the cloud:

- Azure: a template needs permission for each resource in it. A Contributor
  can no longer deploy one that makes it Owner.
- AWS: `iam:AttachRolePolicy` and the other role calls are judged on the role.
  A DynamoDB index needs its own line in a policy
  (`table/name/index/*`). `ec2:AttachInternetGateway` needs the VPC too.
- GCP: Storage Object Creator cannot write over an object. Editor can no
  longer change a cluster's RBAC or read a topic's IAM policy. Compute Network
  Admin reads firewall rules and cannot change them.

**And these now work:**

- AWS managed policies can be attached to a role. One that Nimbus does not
  bundle is refused when it is used, by name.
- Narrow AWS policies on event source mappings, S3 configuration, DynamoDB
  batches, log streams, IAM paths and EC2 creates.
- GCP's narrower roles do their job: they can read the project, pull from a
  subscription, manage node pools and list Cloud Run services.
- Azure roles on one resource group can read it, and follow a deployment.

`docs/IAM.md` says what was checked, where Nimbus differs on purpose and which
checks it does not have.

### Azure: a queue starts a job, and code web apps are built

- **An event-driven Container Apps job runs when messages arrive** on one of
  Nimbus's own storage queues, with a connection secret or a managed identity.
  Other scalers are stored and never fire, and the activity feed says so.
- **A web app is built as it is deployed** when
  `SCM_DO_BUILD_DURING_DEPLOYMENT` is `true` or `1`, and **`az webapp up`
  works**. The build has no network. It installs from
  `~/.nimbus/packages/pip`, `npm` and `nuget`, which you fill once while
  online. `docs/TROUBLESHOOTING.md` has the commands.
- A .NET build uses Microsoft's SDK image, a download of about 1.3 GB the
  first time.
- **`/home` is kept** over a redeploy, a restart and a stop of a code web app.
  A container site has it with `WEBSITES_ENABLE_APP_SERVICE_STORAGE=true`.
- **`az webapp log tail` works** for code, container and function apps.
- With `--persist`, storage queues and their messages survive a restart.
  Before, they could be lost.
- App settings sent as JSON `true` or a number reach the app. Before, they
  were empty.

### Azure: Python, Node and .NET web apps run

- **A web app made with `--runtime PYTHON:3.11`**, or with
  `application_stack` in `azurerm_linux_web_app`, runs in Microsoft's App
  Service image and answers on its hostname. Python 3.10 to 3.13, Node 20 and
  22, and .NET 8. With no code it serves Microsoft's welcome page.
- **Zip deploys work**: `az webapp deploy --type zip`,
  `az webapp deployment source config-zip` and `zip_deploy_file`. Packages
  must be in the zip, unless a build is asked for (above).
- Startup commands, app settings and `PORT` count, and a change restarts the
  app. `az webapp stop`, `start` and `restart` act on it.
- An app that crashes fails its deploy. Its hostname answers 503 with the
  reason and the last lines it printed.
- With `--persist`, a deployed app keeps answering over a restart of Nimbus,
  and a deploy cut short is finished by the next start.
- A function app now restarts when az changes its settings. Before, it kept
  the old ones.
- **Registered az before this version?** Run
  `az cloud update -n nimbus --endpoint-resource-manager https://localhost:4701/`
  (with the slash at the end), or az cannot follow a web app's deployment.
- The first use of a runtime downloads its image: about 450 MB for Python,
  285 MB for Node and 660 MB for .NET.

### Azure: Container Apps jobs run

- **`az containerapp job`** and **`azurerm_container_app_job`** work, with
  manual and scheduled triggers. Parallelism, completion count, retries,
  timeout, init containers and a template given to one start all count.
- Executions can be listed, shown and stopped, and their output is in the
  environment's Log Analytics workspace.
- With `--persist`, an execution goes on through a restart of Nimbus: its
  container is taken up where it is, and not run a second time.
- A schedule that came round while Nimbus was not running is skipped. The log
  says how many were.
- **A container app's secrets are no longer in a plain read of it.**
  `az containerapp secret list --show-values` and `secret set` work,
  Terraform plans with a `secret` block are clean, and a variable with
  `secretRef` has its value in the container. Before, it was missing.
- A container app that refers to a secret it does not have is now refused.
- `az containerapp delete` and `az containerapp env delete` exit 0. They
  deleted and then exited 1.

### GCP: stops that are finished, topics without casualties, deploys without gaps

- **`gcloud compute instances stop`, `start`, `reset` and `create`** return
  when the instance is stopped or running, not before. They take as long as
  the container does.
- An instance that cannot start now fails its create, in gcloud and in
  Terraform, with the reason, and leaves no instance behind. Before, gcloud
  exited 0.
- After a Terraform stop, the state says `TERMINATED` and the next plan is
  clean.
- **Deleting a Pub/Sub topic keeps its subscriptions.** Their topic reads
  `_deleted-topic_`, and messages already there can still be pulled.
- **A Cloud Run update has no gap.** The old revision serves until the new
  one answers, then its containers are removed. Before, each update left one
  more container running.
- A Cloud Run update that fails leaves the old revision serving. Before, the
  service answered 503 until the next good deploy.
- A request still running on the old revision when the new one takes over is
  cut. Cloud Run would let it finish.
- Deleting a Cloud Run revision that can receive traffic, or the latest one,
  is refused.

### Stopping Nimbus part way no longer loses or strands anything

- With `--persist`, whatever Nimbus had accepted and not finished when it
  stopped is finished by the next start: creates, updates, deletes, stops,
  reboots and node pool changes, on all three clouds. Before, depending on
  the type, the next start could report a create as `Failed`, serve the old
  version of an app after an accepted update, show a function as active
  with nothing running, or leave a container behind for good.
- **A create cut short no longer reads `Failed`** and needs no delete and
  recreate. It carries on.
- Deleting a registry, Container App, web app, function app, VM, Lambda,
  Cloud Run service, Cloud Function or GCE instance answers when its
  containers are gone. Most take under a second longer than before.
- Deleting something still being created leaves nothing behind.
- A second EKS node group adds its nodes to the first's, and deleting one
  leaves the other's alone. Deleting an AKS node pool removes its nodes. A
  cluster can be scaled down and up again after a restart.
- If Docker is not running when Nimbus starts, Nimbus waits for it instead
  of marking everything as failed.
- Containers an older version left behind still need `docker rm -f`.

### A subnetwork or network in use is not deleted

- **`gcloud compute networks subnets delete`** and **`networks delete`**
  are refused while something uses the subnetwork or network, naming one
  user. Before, they answered success, deleted the instances and GKE
  clusters on it and left their containers running.
- Delete the instances and clusters first; stopping an instance is not
  enough. `terraform destroy` already works in that order.
- Deleting a GKE cluster now answers when its containers are gone, so
  `terraform destroy` of one takes a few seconds longer and an apply
  straight after it works. Stopping Nimbus part way no longer strands them
  with `--persist`: the next start finishes the delete.
- A network given as `global/networks/n`, or not given at all on an
  instance or firewall rule, is understood as Google documents.

### An interrupted AKS or EKS delete is finished by the next start

- Stopping a `--persist` Nimbus just after deleting an AKS cluster, or its
  resource group, left k3s containers behind for good. The same on EKS
  brought the cluster back, or left it DELETING for ever. The next start now
  finishes the delete.
- An EKS node group whose delete was cut short no longer hangs
  `terraform destroy`.
- `az aks delete` and `az group delete` return when the cluster's containers
  are gone, about a second later than before.
- Deleting a cluster the moment it is created no longer leaves a container.
- Containers an older version left behind still need `docker rm -f`.

### A cluster still starting when Nimbus stops leaves nothing behind

- On GKE, AKS and EKS, stopping Nimbus just after creating a cluster could
  leave its container, without `--persist`.

### gcloud commands over several zones or names work

- **`gcloud compute instances list --zones=a,b`**, and any delete, stop,
  start or create naming two or more resources, now work. gcloud sends
  those as one `POST /batch/compute/v1`, which Nimbus did not serve, so
  they failed at once having done nothing.
- A part that fails reports its own error and the rest are served. A batch
  that cannot be read is refused before anything in it runs.
- With `--enforce-iam`, each part is authorized on its own as the caller.

### Compute lists honour filter, order and paging

- **`gcloud compute networks list --filter=name=net1`** prints net1 only.
  Before, every Compute list but operations ignored the filter, and gcloud
  does not re-check a global list, so networks, firewall rules, regions
  and zones printed rows the filter excluded, with no warning. Terraform's
  `google_compute_subnetworks` data source had the same fault.
- The filter reads nested fields, numbers, booleans, labels and lists, and
  the nested brackets gcloud sends for three clauses -- which
  `operations list` refused until now. What it does not read is a 400
  naming it.
- Lists are in name order, as Google documents, and page with
  `maxResults` and `pageToken`. `filter` with `orderBy` is refused on a
  non-aggregated list, as Google documents, operations included.

### Compute operations are listed

- **`gcloud compute operations list`** shows the operations Nimbus
  recorded, for the zone, region, global and aggregated lists. Before, all
  four answered 404 and gcloud printed "Listed 0 items" with a warning.
- **`--filter`** narrows on the server, in the regex form gcloud sends and
  AIP-160 `=`/`!=`; anything else is refused with a 400 naming it, never
  ignored. **`--page-size`** pages with `maxResults` (up to 500) and
  `pageToken`. Results are in name order, which is now time order:
  operations carry Google's `operation-<epoch ms>-...` names.

### A scale-in drains the node first

- **AKS, GKE and EKS scale-ins cordon and drain the node** before removing
  it, through the Eviction API, so a PodDisruptionBudget is respected.
  Before, the node vanished in about 2 seconds while its pods read
  Running and `readyReplicas` counted them for about 56 seconds.
- **A drain that does not finish in 60 seconds** removes the node anyway,
  after force-deleting the pods still on it, and says so in the log and
  the activity feed, naming them.
- Pods left bound to a removed node (DaemonSet pods) are deleted once the
  node is gone, so none reads Running on a node that does not exist.

### A container web app runs

- **A `DOCKER|image` web app runs** and answers on its hostname, created
  by `az webapp create --container-image-name` or by
  `azurerm_linux_web_app` with a Docker image. Port 80 unless
  `WEBSITES_PORT` says otherwise; app settings are its environment, minus
  the reserved `DOCKER_REGISTRY_SERVER_*`.
- **az's site updates stick.** `az webapp config container set` and
  `az webapp config appsettings set` were answered 200 and lost; they now
  change the site, for every site, and re-run a container site.
- **`az webapp stop`, `start` and `restart`** act on a container site; a
  stopped site's hostname answers 403.

Code-runtime web apps (Python, Node, .NET) came later; see the top of this
section.

### `az webapp create` works on both paths

- **`--runtime`** is no longer refused client-side: `webAppStacks` lists
  Python 3.10-3.13, Node 20/22 LTS and .NET 8 for Linux, in the shape az
  matches. A runtime left out (e.g. `PYTHON:2.7`) is still refused by az
  before any request.
- **`--container-image-name`** no longer crashes after creating the site:
  `publishxml` answers a real publish-profile XML (MSDeploy and FTP, lab
  credentials), and a site reports its plan's tier as `properties.sku`,
  which az reads next. `az webapp show` stopped crashing with it.
- **`az webapp list`** shows sites again: a site created without a `kind`
  gets one derived from Microsoft's table (`app,linux,container`,
  `app,linux`, `app`); a kind the client sent is kept.

Running the site came later: containers and code each have a section above.

### Small leftovers fixed

- **Listing Compute operations** now needs
  `compute.{zone,region,global}Operations.list`, as Google names it, and
  `roles/compute.instanceAdmin.v1` holds get and list on all three
  operation scopes -- so a v1 caller can wait on a regional operation --
  and no longer holds delete.
- **An Image Lambda honours its `ImageConfig`** (EntryPoint, Command,
  WorkingDirectory) and reports it back, and `get-function` reports its
  image, so an `aws_lambda_function` with `package_type = "Image"` plans
  clean after apply.
- **A GCE start or reset interrupted by a restart** now finishes, reading
  `RUNNING` instead of `STAGING` for good.
- **AKS:** a restart no longer counts a stopped agent as a node, and ghost
  Nodes left by scale-downs before 0.29.x are removed at restart and after
  every scale.

Measured and split out as their own jobs (ROADMAP, Intake): drain on AKS
scale-in, `az webapp create`, and serving the Compute operations list.
Null-dropping stays container-app only: of eleven `az` creates measured,
only the container app environment sends nulls, and its echo crashes
nothing.

### Five recorded findings fixed

- **GCP permissions for operations and bucket IAM.** Waiting on or reading
  a Compute operation now needs `compute.zoneOperations.get` (or the
  region/global form), as Google documents, instead of a
  `compute.wait.create` no role grants -- so `roles/compute.viewer` can
  wait on an operation. A bucket's IAM policy needs
  `storage.buckets.getIamPolicy`/`setIamPolicy` on the bucket, and
  `testIamPermissions` needs nothing.
- **A PackageType Image Lambda needs no zip.** `create-function
  --package-type Image --code ImageUri=...` works, mounts nothing over the
  image's `/var/task`, and runs the image's own CMD.
- **A restart finishes an interrupted stop or terminate.** An EC2 instance
  left `stopping`/`shutting-down`, or a GCE instance left `STOPPING`, by a
  `--persist` restart is now stopped or removed and reads
  `stopped`/`terminated`/`TERMINATED`.
- **A container's `command` replaces the image's ENTRYPOINT**, for
  container apps, Cloud Run services and sidecars, as both clouds document.
  `args` alone still keeps the entrypoint.
- **CI:** a failing `docker logs` now fails the Functions timer-lease
  check instead of passing it with an empty log.

Container Apps jobs were measured and split out as their own job (see
ROADMAP, Intake).

### AKS node counts tell the truth

A node pool now reads `Succeeded` only once its nodes have registered,
instead of as soon as their containers start. Scaling a pool down deletes
the removed nodes from Kubernetes, so `kubectl get nodes` matches the pool
instead of listing them `NotReady` for good. This is in the shared k3s
engine, so GKE and EKS scale-downs behave the same way. A cluster whose
creation a `--persist` restart interrupted after its server started, but
before its agents did, now reads `Failed` and names how many nodes it
found, instead of `Succeeded` with fewer nodes than asked.

### `az containerapp env create` and `az containerapp create` work

Both commands failed before creating anything: az checks the location
against the Microsoft.App provider listing, which carried no `locations`
and named types in lower case where az matches `managedEnvironments`
exactly. Every listed resource type now carries the subscription's
22-region list, and hooked types use their registered casing. The create
then succeeded but az exited with a `TypeError`, because Nimbus echoed the
explicit nulls az sends and az's output formatter iterates one; a
container app's body now drops null-valued fields. Terraform is
unaffected.

### Microsoft's container app log query works against Nimbus

A container app's console lands in Log Analytics -- measured on
2026-12-11 for an app created with only `environmentId`, the body
`az containerapp create` sends -- but Nimbus named the table
`ContainerAppConsoleLogs`, while Microsoft's log-monitoring page and every
query on it use `ContainerAppConsoleLogs_CL`. The documented query was
refused naming a column. The table is now `ContainerAppConsoleLogs_CL`, and
the old name is kept as an alias so existing queries and persisted rows
still work.

### Two client warnings in CLIENTS.md

`docs/CLIENTS.md` now says that `AWS_ENDPOINT_URL` set in the shell running
`kubectl` makes every EKS token fail with only `Unauthorized`, and that a
container app's `command` keeps the image's ENTRYPOINT where Azure, per
Microsoft's containers page, replaces it.

### A basic GCP viewer can read pod logs

Basic `roles/viewer` was refused `kubectl logs` on a GKE cluster under
`--enforce-iam`, naming `container.pods.getLogs`, although Google's
permission row lists Viewer (Legacy) for it: the role's `*.get` and
`*.list` patterns do not match `.getLogs`. The role now names
`container.pods.getLogs` explicitly. A wider pattern was rejected because,
of the 31 `container.*.get<X>` permissions on Google's page (read in full
2026-12-11), viewer is denied `deployments.getScale` and
`clusters.getCredentials`, which `container.*.get*` would grant. A viewer
is still refused secrets and `exec`.

### A Key Vault key does only what its `key_ops` permit

A key's `key_ops` was stored, returned and never checked: a key created
with `az keyvault key create --ops verify` answered `az keyvault key
sign` with a signature (az 2.90.0, 2026-12-11). Every crypto operation
-- sign, verify, encrypt, decrypt, wrapKey and unwrapKey -- now goes
through one guard and is refused with 403 `Forbidden` when the key's
`key_ops` does not name it, with a message naming the operation and the
`key_ops` the key holds. Microsoft documents that `key_ops` restricts
operations but not what the refusal looks like, so its shape is
Nimbus's choice, matching the refusal the same endpoint already gives a
disabled key. A key with an empty or absent `key_ops` permits nothing,
as the SDK itself assumes. A key persisted before 2026-12-09 without
`key_ops` is now refused until its operations are set with
`az keyvault key set-attributes --ops`.

### The Windows Terraform job waits long enough for Nimbus to start

`terraform examples (windows)` failed once at its "Start Nimbus" step
(run 48645228012) because its readiness wait -- 30 tries, about 32
seconds -- gave up roughly 0.3 s before the server finished starting.
Startup took 32.3 s on that run and 4.7-11.4 s on three passing ones.
The Windows step now waits on a 120-second deadline, bounds each curl
with `--max-time 2`, fails at once with the server's log if the process
exits, and prints how long startup took. No Nimbus code changed.

### GCP settles what a restart interrupted

The third application of the settle rule, after Azure (2026-12-06) and
AWS (2026-12-10). GCP's reattach adopted every engine's containers and
settled no resource, so a `--persist` restart that interrupted a create
left the resource as it was, for ever. Recorded as a Known limit from
reading the code; measured against gcloud 592.0.0 now, and the three
kinds turned out to be three different shapes.

**A GCE instance** stays `PROVISIONING` — measured, a create pinned to a
non-local image and SIGTERMed during the pull read PROVISIONING
immediately after the restart and sixty seconds later, with no container.
A failure settles to `TERMINATED`, because GCE has no status for one, and
that keeps the instance startable, which is what the retry decision needs.
Only PROVISIONING is settled: `STAGING` and `STOPPING` belong to a reset
and a stop, and what a restart should do with one of those is unmeasured.

**A Cloud Run service** stays `reconciling: true` with
`CONDITION_RECONCILING`. Run has a transient state and that is it, since
the provisioning goroutine records its own finish. A running container
settles it succeeded even where the readiness probe never did — the rule
working as designed, and what Azure's container apps on the same engine
already do.

**A Cloud Function has no transient state at all**, which is worse.
`fillFunction` writes `state: "ACTIVE"` at the create, before anything is
built, and nothing is written to the body on success — so an interrupted
create kept a false SUCCESS: measured, ACTIVE after the restart with its
container exited and a 502 from its own url. A client was told the
function was ready while every call failed. Its settle therefore needs a
third condition — ACTIVE, no running container, and no `nimbusDeployed`
marker, written once the deploy really finishes. Without the marker the
settle would call a function that deployed fine and whose container later
crashed a failed deployment. The create still writes ACTIVE, because a
`DEPLOYING` there could stick in Terraform state for ever.

The live measurement caught a defect the unit tests could not: a Cloud
Run service's container is labelled with its *revision's* resource id, so
asking about the service's own id could never match, and a service whose
container was plainly running settled failed. The test had labelled its
container with the service id and so could not fail.

Nothing was needed for the start window — both `Found` types already
carry Docker's `Status`, and `Shutdown` already waits on all three
engines.

### A subscription reads as it lists, and a management group holds subscriptions

The two "Leaves out" items on "a limited service principal can `az login`
under `--enforce-iam`".

**Reading ONE subscription follows the same rule as listing them.** The
exemption that stopped `GET /subscriptions` being judged at scope `/`
named only the LISTING, so a single read stayed judged by
`Microsoft.Resources/subscriptions/read` at the subscription's own scope
— and a principal whose only assignment is BELOW the subscription was
refused the very subscription the listing had just shown it. Measured
with az 2.90.0: `az rest` listed `00000000-...` and was then Forbidden
reading it, with the resource group itself answering 200 as the control.
What settles the direction is that the listing already returns the whole
subscription object, so it discloses every byte the single read would:
refusing the read protects nothing and only makes two calls disagree.
One function decides both now. It stays a read rule — a delete is still
refused — and a caller with no assignment anywhere is still refused, so
an empty listing and a refused read agree.

**A management group holds subscriptions, and an assignment there reaches
them.** Management groups have existed since Milestone 25 and nothing
recorded their membership, so the scope above a subscription governed
only the group object. `az account management-group subscription add`
and `remove` now work — their exact path, read off `--debug`, is
`PUT|DELETE /providers/Microsoft.Management/managementGroups/{g}
/subscriptions/{sub}?api-version=2021-04-01` — and `show --expand` lists
the members as `properties.children`, only on the expand, as real ARM
gates it. A subscription has one parent, so joining a group leaves
whichever group held it before. An assignment at a group now stands at
each member subscription and therefore at everything under one, the same
scope inheritance a subscription has over its resource groups: measured,
a management-group Reader lists the subscription, reads it and reads a
resource group inside it, is refused a write, and loses all of it the
moment the membership is removed. Groups stay flat, which is the
existing stated choice.

Routing the new path opened a gap the same change closes: an action
Nimbus cannot name is refused rather than allowed, so the membership call
answered 403 to everybody, Owners included, until it was mapped. The
three action strings are verbatim from Microsoft's RBAC reference; the
scope is a stated divergence, since the management-groups guide puts the
write at the child subscription and a group write at both the target and
current parent — three scopes for one call, where Nimbus checks the
subscription alone.

### A restart settles what it interrupted, and keeps a metadata port

Four restart and lifecycle gaps, three recorded as "Leaves out" lines on
earlier work and one found while measuring them.

**An instance with no container left a lying state.**
`applyInstanceChange` returned early when the engine had nothing
registered — a launch that failed, or a restart that found no container —
and only Terminate had a branch there. The handler has already written
the transient state the action moves to, so `start-instances` answered
200 "pending" and was still `pending` 110 minutes later, and
`stop-instances` stuck on "stopping". A start now boots it again; a stop
lands on `stopped`; a boot that succeeds clears the `stateReason` a
previous failure left.

**A metadata listener did not survive a restart, silently.** The address
is baked into the container's environment when it starts, so only the
port it was already told about is any use. `reattach.go` said that port
"would be a different one" — true only because nothing recorded it, where
SSH has recorded `nimbusSSHPort` since Milestone 11. Now recorded, and
the listener comes back on it, in all three clouds; a stop/start had the
same fault by a third route. If the port has been taken there is no
listener, which is the honest state that comment described.

**A restart left a Lambda `Pending` for ever**, and worse than stuck:
reattach adopts the container, so the invoke path's own Pending gate was
bypassed and `aws lambda invoke` answered `ServiceException ... EOF`
after four retries. `restart_interrupted.go` applies Azure's settle rule
to AWS — up means it finished, stopped or restarting means it failed,
none at all means it was interrupted.

**The funcs engine waits for starts in flight**, as run and vm have since
2026-12-05 and 2026-12-04. Not a leak in the ordinary case, because the
shutdown sweeps by label; the window it closes is `docker run` itself.

**Closed by measurement:** starting a failed function again was already
correct — the invoke refuses with `ResourceConflictException` naming the
reason, which is what real Lambda does too.

**Found and not fixed at the time:** GCP settles nothing a restart
interrupted, the same shape. Measured and fixed in the same release — see
"GCP settles what a restart interrupted" above.


### GCE instance verbs ask for the permission Google publishes

Every GCE instance verb derived a permission no role grants. `shapeOf`
walks a Google path as alternating collection/name pairs, so a trailing
verb became a collection with no name and the method rule made it
`create` — `compute.stop.create`, `compute.setMetadata.create`, and so on
for all seven. The resource was wrong the same way and for the same
reason: a verb reported "the project" rather than the instance, so a
binding scoped to one instance could never match and refusals named the
wrong thing.

**It was masked by exactly one wildcard.** `roles/compute.admin` is
`compute.*`, which matches the malformed name too, so the only bundled
role anybody would use for this passed and nothing failed.

Not fixable by shape — `/instances/{i}/disks` is identical and `disks`
really is a collection — so `resourceVerbs` joins `compositeCollections`
as a table. The names are sourced from each verb's own REST reference
page and from the Compute Admin role block, because the malformed names
are exactly what guessing produces.

`roles/compute.instanceAdmin.v1` is now bundled, as an approximation
derived from Google's verbatim description, and is what makes the fix
provable: without a narrower role, only `compute.*` could work an
instance. It is declared as granting IAM, sourced — Google's list for it
names `compute.instances.setIamPolicy`.

`roleReaches` in the role guard no longer counts a *read* as reach. It
demanded `compute.subnetworks.setIamPolicy` from a role whose networking
access is read-only, so the test written to prevent over-grants was
requiring one.

**Found and not fixed:** `operations/{op}/wait` and Cloud Storage's
`b/{bucket}/iam` share the shape; their correct names were not fetched,
and widening the table without them would be the same guess again.


### GCE instance verbs, and a boot that reads current metadata

`setLabels`, `setTags` and `setMachineType` answer, an instance always
carries a `tags` object, a changed `startup-script` or `nimbus-image`
takes effect at the next boot, and the documented metadata size limits
are enforced.

Two of the four were worse than the roadmap recorded. **`setTags` was not
a 404** — gcloud crashed client-side (`AttributeError: 'NoneType' object
has no attribute 'items'`) and sent nothing, because Nimbus's instance
body carried no `tags` object for it to read. **A changed
`startup-script` never ran**: it is baked into container env at `docker
run`, which cannot be changed, so a stop/start re-ran the *original*
while the metadata server answered the new one.

The container is replaced only when the image changed, so an ordinary
stop/start still keeps the instance's filesystem — verified live, a file
written into an instance survived a reset that changed its script.

Nimbus's choices, labelled as such because no Google page states them:
412 `conditionNotMet` for a stale label or tag fingerprint; the 400
refusing `setMachineType` on a running instance; the 400 for the size
limits (the limits are Google's — 512 KB total, 128 bytes a key, 256 KB a
value); and `nimbus-image` taking effect at the next boot. The machine
type is cosmetic: no CPU or memory limits are modelled.

**Found and not fixed:** every GCE instance verb derives a permission no
role grants (`compute.stop.create` for `stop`, and so on), masked because
`roles/compute.admin` is `compute.*`. See the ROADMAP for the
measurement.


### GCP basic roles: the viewer in-cluster over-grant, and a checked audit table

In-cluster the GKE webhook turns a Kubernetes request into
`container.<resource>.<action>`, so the basic `roles/viewer`'s unexcluded
`*.get`/`*.list` was read access to every Secret in every cluster in the
project. It now carries `Excluded: ["container.secrets.*"]`, the same
exclusion `roles/container.viewer` has had since 2026-12-05.

**Only viewer was narrowed, and that is a finding.** The work was briefed
as two over-grants; Google's own per-permission rows list all five
`container.secrets.*` permissions under Owner (Legacy) and Editor
(Legacy), so narrowing editor would have been an under-grant invented to
fix a claim the measurement contradicts. A bare "Editor" in a per-ROLE
block on the same page is the predefined Kubernetes Engine Editor, a
different role.

Proven live on a two-node k3s cluster: a caller holding only the basic
`roles/viewer` listed configmaps and was refused secrets naming
`container.secrets.list`, while a basic `roles/editor` caller listed
secrets on the same cluster at the same instant.

The audit's record is now a table carrying Google's verdict, Nimbus's,
and the source with its read date, guarded three ways: the catalogue must
match, every divergence must carry a reason, and the divergence set must
be exactly the declared one. **The drift gap cannot be closed in-repo** —
a test may not reach the network — so re-reading the URL and updating the
table is the only check there is, and the coverage (about 315k of
1,521,684 characters, with the offsets listed) is recorded rather than
implied.

One divergence is declared and not fixed: Google lists Viewer (Legacy)
for `container.pods.getLogs`, which Nimbus's `*.get`/`*.list` do not
match — an under-grant, the opposite of this job's subject, reported for
a future one.


### Key Vault: key_ops defaults, a certificate's name, and the secret kid

Three correctness items reported by earlier jobs and left unfixed as out
of scope. Two of the three premises did not survive measurement, and
saying so was most of the work.

**A key created with no `key_ops` gets its type's capabilities** -- RSA
all six, EC sign and verify. `az keyvault key create` without `--ops`
sends none and Nimbus stored none, and azure-keyvault-keys computes
`frozenset(key.key_ops or [])`, so an absent list permits NOTHING.
Measured with a control: `sign` worked (it needs the private half, so it
goes to the server) and `verify` failed inside the client; the same key
with `--ops sign verify` verified. No Microsoft page states a default, so
the set is Nimbus's choice, labelled as such, derived from what the key
type can perform and shared with `crypto.go` so advertised and
performable cannot drift. An explicit `key_ops` is never widened; an
explicitly empty one is honoured.

**A certificate holds its name** against a standalone key or secret, 409
`Conflict`. The old behaviour did not merely collide -- it shadowed the
certificate, so `secret show` returned a plain value where the PKCS#12
bundle had been, which is how a client loads a certificate's private key.
Both the refusal and the status are Nimbus's choices and the code says so.
Two pre-existing tests asserted the old behaviour, each admitting in its
own comment that it was unchecked; their per-version property is unchanged
and now arranged through the store.

**A secret bundle carries the certificate's `kid`.** Fully sourced: the
SDK declares the field on `SecretBundle` and `DeletedSecretBundle` and not
on either list shape, meaning the key backing the certificate.

Twelve injections, each verified to be in effect by grepping for the
injected text first. One did not bite, and the comment it was meant to
defend turned out to be wrong rather than the test weak: a guard in the
store would not block a certificate's own create, because
`createCertificate` registers the certificate last. Both comments now say
what is actually true. One test of mine caught a real mistake while being
written -- `deletedBundleJSON` serves both the deleted read and the
deleted list, so `kid` leaked into the list.

Reported and not fixed: `key_ops` is not enforced server-side, so Nimbus
will sign with a verify-only key.


**Three small gaps: a DynamoDB index's start key, container leases, Key
Vault backup.** Three Intake items in one job, independent of each other
and each small on its own.

- **An index read's `ExclusiveStartKey` must carry the index's keys.**
  Measured with aws-cli 1.40.33 before the guard: a Query naming a global
  index with the table's key alone answered 200 with `Count: 0` and
  `ScannedCount: 1`, resuming past the only item on a token no index page
  could have produced. Strictness rather than correctness -- the resume
  goes by the table key, which an index key always contains -- and safe
  against Nimbus's own tokens, because an index page's `LastEvaluatedKey`
  already carries both and the guard checks the same set that emits them.
  The refusal's text is Nimbus's wording and says so.
- **A container can be leased.** `az storage container lease acquire`
  answered `Unsupported container operation` while a blob lease in that
  same container worked. The five actions have ONE implementation: the
  blob lease's mechanism is type-agnostic, so a `leased` interface
  carrying only what differs serves both. The write guard covers Delete
  Container, Set Container Metadata and Set Container ACL, and
  deliberately not the reads nor the blobs inside, because Azure leases a
  container and its blobs separately. Get Container Properties had its
  lease headers hard-coded to unlocked/available; they are derived now.
- **A key and a secret can be backed up and restored.** Both were 501 and
  restore answered 405 with no route; `POST /keys/restore` was also
  classified as `keys/create`, so a role that could create keys could
  restore one. The wire shape is from the SDK (`value`, unpadded
  base64url) and the semantics from `az keyvault key restore --help`. The
  blob is the persistence form, sealed with AES-256-GCM under a secret
  from the new `core.SigningKey.Derive`, so **a backup cannot be restored
  into a different Nimbus** -- which is not a convenience choice but what
  falls out of keeping the private half unreadable, and it reproduces
  Azure's own subscription boundary.

Verified with the real clients: aws-cli 1.40.33 for the first, az 2.90.0
for the other two -- including a signature made BEFORE a backup verifying
against the restored key, which is the proof the private half
round-tripped.

Fourteen injections. Five reported no teeth at first and each was
diagnosed rather than papered over: two were never in effect (one did
not compile, one did not match its own pattern after gofmt re-aligned
the line — both caught by grepping for the injected text before running
the test), two were missing test cases (the `backupDoc` kind check,
decorative until a mislabelled blob could be sealed to test it; and
asking for the index's own keys alone, which refuses the same requests
with a worse message), and one was genuinely untested code, now
deleted. One injection found a defect in a test of my own -- the backup blob's DER assertion missed the key
entirely, because `encoding/json` writes a `[]byte` as base64, so an
unsealed blob contains no raw DER. And the DER assertion exists at all
because `TestNoResponseEverCarriesPrivateKeyMaterial` searches for JWK
member NAMES at any depth, so a `{"value": "<base64>"}` body passes it
however much it leaks: demonstrated by injection.

**CloudWatch Logs filter patterns: all three forms.** A JSON pattern
(`{ $.level = "ERROR" }`) and a space-delimited one
(`[ip, ..., status_code = 4*, bytes]`) were refused by name, and before
that compared literally against each message as a substring -- which
matched nothing and came back EMPTY, indistinguishable from "nothing has
been logged yet", the ordinary state of a log group somebody is looking
at for the first time.

- **One condition evaluator, two forms.** The two structured forms differ
  in exactly one thing -- where the left-hand side of a comparison comes
  from -- so the operators, the precedence, the wildcards and what an
  absent operand means are written once in `logs_filter_cond.go`. The
  space-delimited commit does not touch that file, which was the test of
  whether the split was right.
- **Precedence is AWS's own, and stated outright**: "() > && > ||". A flat
  list of terms folded left to right -- the bug the DynamoDB condition
  parser was rewritten for -- computes `(A || B) && C` where AWS computes
  `A || (B && C)`, which is not a missing feature but silently wrong rows.
  AWS's own examples rule the fold out: two differ ONLY in the
  parentheses, and the unparenthesised one is documented as matching while
  the parenthesised one is not.
- **A selector that does not resolve is ABSENT**, and absent matches
  nothing -- not even `!=`, because AWS gives `NOT EXISTS` for asking
  about absence. `=` compares NUMERICALLY when both sides are numbers,
  since AWS documents `{ $.number[0] = 1e+3 }` as matching the number
  1000 and `1e+3` is not the text `1000`; a QUOTED number is text, or a
  pattern about a string field would silently become an arithmetic one.
  Ordering against a non-number is false rather than an error. A message
  that is not JSON does not match and does not error: one plain-text line
  cannot fail a whole query.
- **A bracketed or double-quoted run is ONE field**, which AWS states and
  which is what makes an Apache line seven fields rather than thirteen.
  Three rules AWS does NOT state are Nimbus's, each chosen so every
  documented example works: a line needs at least as many fields as the
  pattern names rather than exactly as many (AWS's own `[w1=ERROR, w2]`
  names two against a seven-field line); the bracket and quote delimiters
  are stripped from a field; and `&&` binds tighter than `||` here too.
- **`%regex%` and `$.*` wildcard selectors are refused by name**, each
  for a reason of its own rather than being unbuilt, and both are Known
  limits in `docs/ROADMAP.md`. Go's RE2 accepts a strict superset of
  CloudWatch's dialect -- which forbids `(` and `)` outright -- so
  building the regex on `regexp` would make a pattern work here and fail
  against real AWS. `IS NOT` and `EXISTS` are refused because AWS itself
  does not support them, which the refusal says.
- **The refusal test is gone, replaced by a test of what works.** Both
  forms it listed now work, so left alone it would assert that a working
  feature is refused -- the third time a refusal list has rotted here.

Measured with aws-cli 1.40.33 against live events including one that is
not JSON. Twenty-one injections across the two phases. Two were instructive
rather than confirming: the container guard in the comparison was dead
code -- `logTextOf` and `logNumberOf` already reject an array or object,
because neither has a text or numeric form -- so it was deleted and the
reasoning kept in its place; and one "no teeth" result was a bad
injection rather than a weak test, because changing only `parseOr` left
`parseAnd` consuming `&&` first and precedence survived.

**EKS authentication: a CONFIG_MAP cluster reads its aws-auth ConfigMap,
and a cluster's authentication mode moves forward.** The 2026-12-09
enforcement pass did the policy side of EKS access; this is the
authentication side.

- **A CONFIG_MAP cluster reads `kube-system/aws-auth`.** `mapRoles`,
  `mapUsers` and `mapAccounts` all decide. Before this, a CONFIG_MAP
  cluster -- which is what a cluster created with no `accessConfig` is --
  admitted its creator and nobody else, and said so in the refusal, so
  the default mode was usable by exactly one principal. The document is
  YAML in a string field and the main module is stdlib-only, so it is a
  narrow hand parser over the subset those three fields use, following the
  `hosts.toml` precedent; anything it cannot read with certainty is
  refused and named, because a mis-read mapping is an authentication
  decision made on misunderstood text. Read on every review rather than
  cached, as aws-iam-authenticator does, so an edit takes effect at once.
  A 404 means "no mappings" and any other error is refused saying why: a
  cluster that cannot be read must not read as a cluster that mapped
  nobody.
- **The real finding was the test seam.** Nothing in the repo tested the
  cluster-API path at all -- no TLS stand-in anywhere in `internal/aws`
  or the k3s engine -- so `serviceAccountAnnotations` is production code
  covered only by the live CI jobs. Following it as-is would have put an
  AUTHENTICATION decision in the same place: the `vm.Engine.Reattach`
  trap, a function that works and a wiring nothing exercises.
- **`UpdateClusterConfig` moves the authentication mode, one way.**
  `aws eks update-cluster-config --access-config authenticationMode=X`
  answered a 404; the mode was validated only at create, so a cluster
  could never leave the mode it was born in. The Update's shape comes from
  botocore's own EKS model, and the one-way ordering is derived from two
  sentences AWS states verbatim rather than invented. The check sits
  inside `store.Update` with the write, because read-decide-write is the
  get-then-put this project has a rule about.
- **`API_AND_CONFIG_MAP` meant nothing before this.** The webhook branched
  on CONFIG_MAP alone, so the middle mode consulted only access entries --
  the one thing that mode exists to avoid, since it is how a cluster
  migrates without an outage. Both decide now, entries first, which AWS
  states verbatim on exactly one of its three pages on the subject.
- **A latent lost update on an EKS cluster, found by CI's `-race` leg.**
  The provisioner's failure and success writes and the delete's DELETING
  write each loaded the cluster, set two or three fields and handed the
  whole struct back -- the get-then-put this project has a rule about. It
  was harmless until `UpdateClusterConfig` gave it something to clobber:
  the call answered `Successful` and the provisioner restored the old
  mode. All three now change fields through `store.Update`;
  `saveEKSCluster` is left to the create, which writes the whole resource
  because it is making it. The substitution identified the site and the
  negative control made it trustworthy -- the obvious suspect, the write
  that holds a struct across a container start, turned out not to be it.
- **Access entry types other than STANDARD became a Known limit rather
  than a build**, and the measurement report's 0.25 sizing was wrong about
  it. A Nimbus EKS cluster's nodes are k3s agents that join with
  `K3S_TOKEN`, so no node ever presents an IAM token and the webhook never
  reviews one -- an implied node group would be granted to a principal
  nothing consults, which is the accepted-and-inert shape this pass
  existed to remove. `FARGATE_LINUX` also depends on Fargate profiles and
  `HYBRID_LINUX` on hybrid nodes, neither of which Nimbus runs.

**Seven enforcement gaps are closed by BUILDING.** Each was something
stored or accepted and then read by no decision -- the worst of the three
states, because the configuration says one thing, the emulator does
another and nothing errors.

- **A role's trust policy decides a plain `sts:AssumeRole`.** It was
  already evaluated on the web-identity and instance-credential paths, so
  what was missing was the third; the Intake note saying it was "stored,
  never evaluated" was wrong. Gated on `--enforce-iam`, unlike its two
  siblings, because `resolveCaller` does not consult the flag -- a key
  naming a role resolves to that role either way, and
  `TestWithEnforcementOffNothingIsRefused` is a named test for that
  contract. Assuming a role that does not EXIST is refused under
  enforcement too; it used to hand out credentials.
- **A Lambda function's resource policy decides who may invoke it.**
  `AddPermission` stored EVERY principal under `"Service"`, so a document
  naming an IAM role misstated the principal's KIND and nothing it said
  could ever match -- feeding it to the evaluator would have been inert
  code. The principal is classified now (an ARN or a 12-digit account id
  is `AWS`, `*` is any principal, anything else is a service namespace),
  and the statement's `Resource` is the QUALIFIED ARN when AddPermission
  names a qualifier, which is what makes "may invoke prod but not
  `$LATEST`" writable. `Effect` stays `Allow`: real AddPermission only
  creates Allow statements too.
- **A token's OAuth scope decides on GCP.** Additive, as OAuth is: the
  question is whether ANY scope in the set permits the permission, an
  unknown scope grants nothing and an empty set grants nothing -- which is
  what a real GCE instance with no scopes can do. Measured through a
  recording listener, gcloud 592.0.0 asks for SIX scopes at once, four of
  them outside the table, so a rule of "every scope must be mapped" would
  have refused gcloud's own token. The table quotes each scope's published
  description beside it, because Google's scope list states no
  scope-to-permission rule and the derivation has to stay auditable.
- **A SAS's signed request headers and query decide.** `srh`/`srq` were
  refused by name, and the refusal was hiding a layout that could never
  have verified: the query parameter carries only the NAMES while the
  signature covers `name:value` lines read off the request, where Nimbus
  signed the comma-joined name list. Settled by an oracle --
  azure-storage-blob 12.31.1 signing offline with a key the test chose --
  which also settled that the value is taken VERBATIM, the opposite of
  GOOG4.
- **A GCS signed URL may be signed over more than its host.** The
  signed-header list was echoed while the canonical header block was
  always the one `host:` line, so a correctly signed URL could never
  verify. A confusing refusal rather than a permissive gap, and fixed with
  the same care.
- **A Pub/Sub dead-letter policy decides when to give up.** After
  `maxDeliveryAttempts` attempts the message is forwarded to the
  dead-letter topic and LEAVES the subscription. A dead-letter topic that
  does not exist keeps the message, because dropping it is the one outcome
  the policy exists to prevent.
- **Two more EKS access policies.** AmazonEKSAdminViewPolicy (which reads
  everything, Secrets included) and AmazonEKSHybridPolicy (`list` on
  `nodes` and nothing else), transcribed from AWS's published tables.

Two of the seven are closed partly by DECIDING, and both are new Known
limits: a user delegation SAS's `saoid`/`suoid`/`skdutid`/`sduoid`, and
AmazonEKSClusterInsightsPolicy -- in each case because the source needed
to write a correct check does not exist offline, and a check written
anyway would be a guess. Known limits go from 29 to 31, and Intake's
buildable total from about 20.25 - 32.75 sessions across 53 sub-items to
about 17.25 - 29.5 across 46.

**Seven Intake sub-items are closed by DECIDING rather than coding**, and
the reasoning is in `docs/ROADMAP.md` under Known limits so it is not
re-litigated -- the 0.25.0 precedent. Nothing changed in the code: every
refusal and every unenforced limit is exactly what it was. Three were
blocked by a project rule or by physics -- HSM key types (there is no
hardware module, and a key claiming one would misrepresent where its
private half lives), P-256K (the standard library has no secp256k1, the
same blocker that closed `registry:2`'s bcrypt route) and Cloud Storage V2
signing (deprecated, and no client here emits it -- `gcloud storage
sign-url` produces GOOG4, which was the oracle that settled GOOG4). Four
are blocked on EVIDENCE rather than effort, and stay conditional: Azure's
numeric rotation-policy minimums and a premium account's snapshot cap
cannot be measured offline, and the pre-2015-04-05 service SAS and
pre-2026-04-06 user-delegation layouts have no client that emits one, so
there is nothing to check a guess against. Those four carried 1.25 of the
60 sub-items' measured 21.5 - 34 sessions, so the buildable total is now
about 20.25 - 32.75 across the 53 that remain; the other three were already
sized at zero. Known limits went from 23 entries to 29 -- the two SAS
layouts share one version ladder and one oracle, so they are one entry
rather than two saying the same thing.

**The SSH key exchange is post-quantum.** `internal/sshd` offers
`mlkem768x25519-sha256` -- ML-KEM-768 and X25519 together, with
`K = SHA-256(K_ML-KEM || K_X25519)` -- ahead of `curve25519-sha256`, which
stays offered, so a client without ML-KEM connects exactly as before. The
module's `go` directive moved to **1.24** for `crypto/mlkem`, which is
what the hybrid needed and the reason this was deferred; the main module is
still stdlib-only, and CI's `oldest supported Go` job now tests 1.24 and
fails if setup-go hands it a different toolchain, which that job's own
comment had asked for and nothing checked.

Measured with OpenSSH_10.3p1 against a live EC2 instance: the client's
default negotiates `mlkem768x25519-sha256` and runs a command (exit 0);
`-o KexAlgorithms=curve25519-sha256` still connects; the hybrid works under
`aes128-ctr` + `hmac-sha2-256`, so strict key exchange still resets the
sequence numbers; a 3 MiB transfer rekeyed **seven** times over the hybrid;
and `nimbus ssh` runs a command over it. OpenSSH 10's warning that the
exchange is not post-quantum is gone -- zero occurrences in a `-vvv` log
where it appeared on every connection before.

Two things about the hybrid are not guessable from the classic exchange,
and both are now protocol facts in `CLAUDE.md`. **K is written as a STRING,
not an mpint**, and the wrong choice works about half the time -- the two
encodings agree whenever the high bit of the hash's first byte is clear, so
with the mpint form injected 4 of 12 real-client handshakes succeeded. An
intermittent handshake failure is worse than one that never works, so the
encoding is chosen per algorithm and a test pins it on a secret chosen to
have that bit set. And **both halves travel in one concatenated string**
with no length field between them, split at the primitives' fixed widths.
All of ML-KEM-only, X25519-only, swapped halves and a one-byte-early split
were injected; each failed both a unit test and the real client.

One thing came with the floor bump and is **not** a fix: Go 1.24's vet
flags a non-constant format string, and it found
`notFound(fmt.Sprintf(...))` in `internal/gcp`. The first conclusion -- a
percent sign in the path coming back as `%!e(MISSING)` -- was wrong,
because `sprintf` there returns its format verbatim when it has no args.
Measured both ways, `/nosuchapi/v1/100%` came back intact under either
spelling. The call was collapsed to one format to satisfy vet, and the
test written to guard it was deleted after it passed with the bug injected.

**The full NovaBank IaC still tells the truth, re-measured end to end.**
All 40 resources in both `us-a` and `eu-a`, on macOS on Apple Silicon with
azurerm 4.81.0 and Terraform 1.16.4, against this commit: 40 to add, 40
added (261 s and 198 s), `plan -detailed-exitcode` 0, a `--persist`
restart and then 0 again, the Key Vault secret read 200 with the value
Terraform wrote, a message through `batch-queue` consumed by the function
(`Executed 'Functions.batch' (Succeeded)`) with no lease or listener
errors after the restart, 40 destroyed (82 s each) and nothing left but
the subscription. The last full run was 2026-12-03, about twenty changes
ago; nothing regressed, and every provider/type pair in the 40 resources'
ids came back camel-case, `Microsoft.Network/trafficManagerProfiles`
included. No Nimbus code changed. One measurement correction is recorded
in `CLAUDE.md`: a queue message's text must be base64 for the Functions
host to decode it.

**And the same run passed on Windows**, against the same commit, on
Windows 11 Home with Terraform 1.17.1, azurerm 4.81.0, az 2.92.0 and
Docker Desktop 4.99.0: both regions 40 to add with no warnings, 40 added
(201 s and 200 s), `plan -detailed-exitcode` 0, a `--persist` restart
reloading 67 resources with no startup warnings and then 0 again, the Key
Vault secret read 200 with a sha256 equal to what Terraform wrote, a
base64 message through `batch-queue` consumed by the function
(`Executed 'Functions.batch' (Succeeded)`, 58 ms and 55 ms) with no
lease or listener error after the restart, 40 destroyed (82 s each) and
nothing left but the subscription -- and in `eu-a`, zero `us-a` or
`eastus` references in the store. The Terraform code was verified
byte-identical to the Mac copy by git blob hash first, so the two legs
measured the same thing. No Nimbus code and no IaC change was needed.
Two Windows environment facts are recorded in `CLAUDE.md`: `go test
-race` cannot run there without a C toolchain, and `nimbus env azure`
emits PowerShell rather than `export` lines.

**An AKS cluster interrupted by a restart no longer stays `Creating`.**
With `--persist`, stopping Nimbus just after a cluster's create, before
its container existed, left it `Creating` for good. After the restart it
now reads `Failed`, with `ProvisioningInterrupted` and a message saying
to delete the cluster and create it again.

**VMs, container apps, function apps and registries interrupted by a
restart no longer stay `Creating`.** After a `--persist` restart, each one
still being created now settles from what Nimbus finds. A running
container means `Succeeded`. A stopped or restarting one means `Failed`.
No container means `Failed`, with `ProvisioningInterrupted` and a message
saying to delete the resource and create it again. Before, all four
could stay `Creating` for good, even with their container running.

**A Traffic Manager profile's `type` keeps its capitals.** az sends the
path in lower case, and Nimbus used to echo it, so `az resource show`
read `Microsoft.Network/trafficmanagerprofiles`. A type Nimbus has a hook
for now answers in its registered casing,
`Microsoft.Network/trafficManagerProfiles`, as real Azure does. A
profile created from now on gets that casing in its id too, so `az
network traffic-manager profile create` returns
`.../trafficManagerProfiles/...`. An id is stable once created: a profile
made before this keeps its lower-case id until it is deleted and created
again.

**Two flaky tests are fixed.** The container app FQDN restart test now
waits for the app's background provisioning, whose last save used to land
after the test had finished. The relative `--home` test picks fresh ports
and tries again when one it chose is taken before the server binds it.
Neither changes how Nimbus behaves.

**`az resource show` without `--api-version` works for eight more
types:** managed identities, container registries, Event Grid topics,
Log Analytics workspaces, Traffic Manager profiles, API Management
services, role assignments and deployments. Each is listed with the API
version az itself sends for it. Management groups still cannot be read
this way, because az rejects their ID before asking Nimbus.

**A failed Lambda's container no longer outlives Nimbus.** A function
whose container failed to start keeps that container so you can read
its `docker logs`, until the function is deleted. If Nimbus was stopped
first, without `--persist`, the container was left behind for good. A
plain stop now removes it with the rest. With `--persist` it is still
kept, and the next start adopts it as before.

**`az containerapp logs show` shows a running app's logs.** It lists the
app's replicas, reads its revision and asks for a log stream token, and
the stream answers the container's own output: the last `--tail` lines,
as JSON or with `--format text`. `--follow` keeps streaming new lines
until you stop it, and `--container` can name a sidecar. `--type system`
is refused by name, because Nimbus records no platform events.

**`az resource show` without `--api-version` works for virtual networks
(and their subnets), storage accounts, key vaults and AKS clusters.**
Each is listed under its provider with the API version az itself sends
for that type, so az can resolve one.

**A failed start leaves nothing behind that lies about it.** Deleting a
Lambda whose container failed to start now removes that container too.
An EC2 instance whose container fails to start reports why in
`describe-instances` (`StateReason` `Server.InternalError`, with the
error) instead of a bare `stopped`, and the half-made container is
removed rather than left behind after terminate.

**`az containerapp logs show` no longer fails with `KeyError: 'name'`.**
A container app now reports its environment as `environmentId` as well
as `managedEnvironmentId`, so az gets past reading the environment. It
still cannot show logs: it stops at "Could not find a replica for this
app" (fixed in the entry above).

**A certificate's secret is marked as managed.** Every secret used to
come back with no `managed` field, so `az keyvault secret list` showed a
certificate's secret beside ordinary ones. It now says `true` for the
secret that holds a certificate and `false` for everything else, so a
plain list hides it as Azure does and `--include-managed` brings it
back. Nothing new is stored: a vault saved before this reads correctly.

**A container app runs the command it was given.** A container app's
main container ignored `command` and `args` and ran the image's own
command, while its sidecars honoured theirs. Both now reach the
container, as they already did for Cloud Run.

**A service still starting at shutdown no longer outlives Nimbus.** A
container app, Cloud Run service or Cloud Function that was still
waiting to answer when Nimbus was stopped was left running, and a
Cloud Function's built image with it. Shutdown now waits for a start in
flight and removes what it made, as it already did for function apps.

**A limited service principal can log in with `--enforce-iam`.**
`az login` as a principal holding Reader at its subscription failed,
because the subscription list was checked at the root scope. The list
now shows the subscriptions the caller holds a role at, above or below,
and is empty rather than refused for a caller with none. **A `.default`
token's audience no longer ends in a slash**: a token for
`{app-id}/.default` carries the bare app id, as Entra's does.

**A GCE instance's metadata can be changed in place.** Changing
`ssh-keys` on a `google_compute_instance` used to fail the apply with a
404 from `setMetadata`, so only `-replace` worked. The metadata is now
replaced as Google documents, with the fingerprint checked and saved
under `--persist`; `gcloud compute instances add-metadata` and
`remove-metadata` work too, and new SSH keys apply at once.

**A relative `--home` works.** `nimbus start --home home3` used to start,
and then every container it asked Docker for was refused, because Docker
reads a relative mount source as a volume name: instances, Lambdas and
everything else that mounts the CA or a file under the data directory.
The home is made absolute as the server starts.

**Lambda functions, k3s clusters and container registries no longer
collide on a host port.** Each picked its port by asking the OS, so a
create while another's container was still starting got the same port
and failed to bind. The port is now chosen and reserved in one locked
step; a Lambda whose publish is refused retries once. **A container app's
`eventStreamEndpoint` carries its subscription, group and name**, so two
apps of one name in two environments no longer share it. **`az resource
show` works without `--api-version`** for the types Nimbus's spec table
covers, container apps and environments included: every provider used to
list no resource types.

**A certificate's key reports `"managed": true`.** Every Key Vault key
used to say `false`, so a certificate's key could not be told from a plain
one, and `az keyvault key list` listed certificate keys it hides in Azure.
A key version is managed now exactly when a certificate was signed with
it; a plain key is still `false`.

**Blob operations honour `If-Match`, `If-None-Match`, `If-Modified-Since`
and `If-Unmodified-Since`.** A stale ETag, an `If-None-Match: *` upload
over an existing blob or a past `If-Unmodified-Since` used to be ignored,
so the write went through and the delete deleted. They answer 412
`ConditionNotMet` now, or 304 for a read that has not changed. **A
container's public access is one setting**: an ARM update reaches the data
plane, and a Set Container ACL reaches ARM. **Set Container Metadata, Set
Blob Metadata, Set Blob Properties and Put Block List are saved** with
`--persist`; a blob committed from blocks used to vanish on restart.

**A running ARM deployment reports `Running`, and a `--persist` restart no
longer strands one.** A deployment used to read `Creating`, which is not
one of ARM's deployment states, for as long as it ran. One caught mid-run
by a restart read `Creating` for ever, because nothing resumes a run. Now
it is marked `Failed` with `DeploymentInterrupted` as Nimbus starts, and
running the same deployment again finishes it.

**DynamoDB refuses `Select=ALL_PROJECTED_ATTRIBUTES` on a read that
names no index**, as AWS's reference says it is allowed only when reading
one; Nimbus used to answer it with every item. **An index read's
`LastEvaluatedKey` now carries the index's keys beside the table's**,
where it carried the table's alone. Paging was already right; a start key
in the old shape still resumes.

**A three-cloud `--persist` restart no longer hands every cluster,
function and service to every cloud.** Clusters, Lambdas and Cloud
Functions, and container apps and Cloud Run services share container
labels across clouds, and each cloud's restart adopted all of them: a
GKE cluster came back reading EKS's `status: ACTIVE` and an `https://`
endpoint, every cluster's body carried the other clouds' fields, and
every mirrored Kubernetes object said it was AWS's. Each cloud now
adopts only its own, as instances already did.

**What a principal may do inside an AKS cluster follows its Azure role**,
with `--enforce-iam`. Every AKS credential used to be the cluster's admin
certificate, so the Cluster User Role alone made you a cluster
administrator. Now a cluster created with Azure RBAC (`az aks create
--enable-aad --enable-azure-rbac`, or azurerm's
`azure_rbac_enabled = true`) hands its users a kubelogin login instead,
and a token from `az account get-access-token --resource
6dae42f8-4368-4678-94ff-3960e28e3630` is that principal inside:
**Azure Kubernetes Service RBAC Reader** reads but not secrets, **Writer**
adds writes, secrets and exec, **Admin** everything but namespaces and
quotas, **Cluster Admin** everything, and a role at
`{cluster}/namespaces/{ns}` -- accepted now -- applies only there. Those
four roles are new or corrected in the catalogue. Kubernetes RoleBindings
still grant on their own. The admin credential keeps its certificate, as
in Azure. Without the flag, or without Azure RBAC on the cluster, nothing
changes; clusters created before this keep the old behaviour until
recreated.

**What a service account may do inside a GKE cluster follows its IAM
role**, with `--enforce-iam`. Every token used to be a cluster
administrator, so a `roles/container.viewer` account could exec into pods
and read secrets. Now a token from `gcloud auth print-access-token` (with a
key Nimbus issued) is that service account, named by its email for RBAC;
viewer reads everything but secrets, developer adds writes, exec and
secrets, clusterViewer gets in and nothing more, admin gets everything;
an account with no container role, or a token Nimbus did not issue, gets
`Unauthorized`. RBAC still grants on its own. Without the flag, and for
the token `nimbus gcp kubeconfig` writes, nothing changes. Clusters
created before this keep the old behaviour until recreated.

**Stopping Nimbus without `--persist` no longer leaves Azure function apps
running.** A SIGTERM used to leave each function app's container up and
its built image (about 3 GB) behind -- including one still starting when
the signal came. Shutdown now removes both, and this run's temporary
deploy directory. With `--persist` they stay, as before. Not done:
container apps, Cloud Run and Cloud Functions still starting at shutdown
can still outlive Nimbus.

**Restarting with `--persist` and several clouds keeps each instance's
SSH where it was.** Every cloud used to adopt every cloud's instances on
restart, so three instances got nine SSH listeners, their recorded ports
moved, and an EC2 instance refused its own key on every port. Each cloud
now adopts only its own instances. Not done: clusters, functions and
container apps still adopt each other's in the same way (found by
reading, not measured).

**Stopping Nimbus without `--persist` no longer leaves instances
running.** A SIGTERM used to leave every EC2 instance, Azure VM and GCE
instance container behind, with nothing left that knew about it. Shutdown
now removes them on all three clouds and closes their SSH ports, including
an instance whose boot was still in progress when the signal came. With
`--persist` they stay running, as before, and the next start adopts them.
Not done: a boot still pulling its image after the 2-minute shutdown
budget can still leak.

**An instance answers real SSH, on all three clouds.** `ssh -i key.pem
user@127.0.0.1 -p PORT` works with the unmodified OpenSSH client:
`nimbus ssh NAME --print` prints the line. The user and key are the cloud's
own: an EC2 key pair (as `ec2-user`, `root`, `ubuntu` or `admin`), an Azure
VM's `adminUsername` and `admin_ssh_key`, a GCE `ssh-keys` line's user and
key. The port survives stop/start and a `--persist` restart, and one host
key per Nimbus home keeps `known_hosts` quiet. The server is new
(`internal/sshd`, standard library only) and runs on your machine, each
session a `docker exec`, so nothing is installed in the image. Proven with
aws-cli, Terraform (google and azurerm) and OpenSSH 10.3. Not done: no PTY,
so a login is a line-mode shell and `ssh -t` fails; no SFTP, `scp` or
forwarding; OpenSSH warns that the key exchange is not post-quantum.
`nimbus ssh NAME` is unchanged.

**A Lambda handler calls AWS as its execution role.** The runtime is given
the role's temporary credentials (`AWS_ACCESS_KEY_ID`,
`AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`), as in real Lambda, so with
`--enforce-iam` a handler may do what its role allows and nothing more.
Before, every handler ran as the account root. A role that does not exist
or does not trust `lambda.amazonaws.com` gives the handler a key that
every call refuses. Also: a temporary (`ASIA`) access key that matches no
role, such as one issued for a role deleted since, is now refused instead
of being treated as the account root; plain keys such as `nimbus` are
unchanged. EKS access entries were re-measured with kubectl for each
policy and needed no change. Proven with a boto3 handler. Not done: GKE
and AKS still authorize every cluster caller as an admin.

**An EC2 instance or an Azure VM with an identity gets credentials for it.**
Code inside an instance can now authenticate as the instance, with no key
on disk, on all three clouds (GCP has since Milestone 26). An EC2 instance
launched with an instance profile reads its role's credentials from its
metadata endpoint, as botocore expects; calls made with them are the role's,
so with `--enforce-iam` the role's policies decide. A role that does not
trust `ec2.amazonaws.com` yields no credentials. `DescribeInstances` now
reports the profile, so a Terraform plan after applying `iam_instance_profile`
is clean. An Azure VM gets a metadata endpoint named in
`AZURE_POD_IDENTITY_AUTHORITY_HOST`, which msal and azure-identity read, and
its managed identity's token carries the identity's principal, so ARM RBAC
decides by the identity's assignments. Proven from inside the instances with
the AWS CLI, boto3 and azure-identity. Not enforced: credential expiry.

**The GCP role catalogue no longer grants more than Google's roles on the
permissions that matter most.** Each bundled role is now checked against
Google's published role lists, read on 2026-12-04, on 27 permissions:
acting as and minting tokens for a service account, creating its keys,
deleting things, writing instance metadata, cluster credentials, custom
roles and deleting the project. A role nobody declared fails the test. It
found six over-grants, now fixed: Service Account Admin could act as any
account; Compute Network Admin could create, update and delete firewalls;
Owner and Editor could mint tokens for and sign as any service account and
could delete objects; Editor could delete the project and create or update
custom roles. Two of these (firewall writes and object deletes) were
reachable through ordinary requests; the rest showed only in `nimbus can`
and `/api/authz`. Permissions outside the 27 are still not checked.

**A DynamoDB secondary index returns what it projects.** A Query or Scan
that names an index used to return the whole item whatever the index's
projection, and a Scan of an index read the whole table. Now KEYS_ONLY
returns the index and table keys, INCLUDE adds its `NonKeyAttributes`, ALL
returns the whole item, and an index holds only the items that carry its
keys, for global and local indexes alike. A global index refuses
`Select=ALL_ATTRIBUTES` or a `ProjectionExpression` it cannot answer from
what it projects, as AWS does; a local index fetches the rest from the
table. An unknown `IndexName` is refused instead of answered from the base
table. The refusals are `ValidationException`s whose wording is Nimbus's
own. Proven with the AWS CLI, before and after a `--persist` restart.

**Two container apps created at the same time get two host ports.** The
`run` engine (behind Container Apps, Cloud Run and function apps) used to
ask the OS for a free port and nothing else, so two starts in flight both
chose 9500 and the second container failed with `port is already
allocated` -- 2 of 5 Terraform applies at default parallelism. It now
reserves each port it hands out until the start finishes, skips the ports
of services it already runs, and retries a start once on the next port if
Docker still reports a clash. Proven with azurerm 4.81.0 at default
parallelism: 6 of 6 fresh applies of two apps succeeded, on 9500 and 9501,
both reachable, clean plans before and after a `--persist` restart.

**A container app's FQDN carries its environment.** It is
`{app}.{envlabel}.{region}.containerapps.nimbus.localhost:{port}` now, as
real Azure's is `{app}.{envlabel}.{region}.azurecontainerapps.io`, so two
environments can each hold an app of the same name; before, both got
`{app}.containerapps.nimbus.localhost` and every request reached one of
them. Requests are routed by the app's stored FQDN, and Nimbus mints a TLS
certificate for each live environment's domain from its own CA at
handshake time, so nothing new has to be trusted. An app created before
keeps its one-label FQDN until it is rewritten. Proven with az and curl
and with azurerm 4.81.0, before and after a `--persist` restart.

**An ARM deployment waits for every long-running resource it creates.** It
used to wait only for nested deployments, so a template with a VM reported
Succeeded while the VM was still Creating, and `reference()` on the VM read
a body that had not been filled yet. Any type that provisions in the
background (VMs, AKS clusters and node pools, container registries,
container apps, function apps, nested deployments) is now awaited before
the next resource starts, and its failure fails the deployment with its own
reason. Proven with `az deployment group create`: the template's output
reads the VM as Succeeded, and no poll saw the deployment done before the
VM, before and after a `--persist` restart.

**The plan overlay relates pending resources inside module calls.** It used
to read only the root module's references, so a pending resource declared
in a `module` block carried none and the network view put it on the orphan
strip. References inside a module are now qualified by the change's module
instance, a `var.` is followed to the calling module's input and a module
output into the module that declares it, nested modules and `count`/
`for_each` instances included; a counted resource in any module finds its
own configuration too. As before, only an address that is itself a pending
change is kept. Proven with Terraform 1.16.4 on a config with a nested,
a for_each and a count module: all six module resources link to their VPC.

**A Key Vault name is global.** A second vault with a name a live vault
already holds -- in any resource group or subscription, in any casing -- is
refused with 409 `VaultAlreadyExists` and Microsoft's message; Nimbus used
to accept it, and the two ARM resources then shared one data-plane vault's
secrets. `checkNameAvailability` now reports a live vault's name as taken.
Updates, the soft-deleted conflict and `createMode: recover` are unchanged.
A `--persist` store that already holds duplicates loads unchanged and logs
one warning per duplicated name. The status is Nimbus's choice: Microsoft
names the code but no page states the status. Proven with `az keyvault
create` and Terraform's `azurerm_key_vault`, before and after a restart.

**EKS access entries decide who reaches a cluster and what they may do.**
The token webhook used to answer `system:masters` for every token. Now each
cluster has its own token-review and authorize webhooks: a `get-token`
token is mapped to its IAM principal, which needs an access entry (or, on
a CONFIG_MAP cluster, to be its creator), and the entry's associated
policies (ClusterAdmin, Admin, Edit, View, from AWS's published tables, at
cluster or namespace scope) decide what it may do, alongside any RBAC bound
to its groups. The full access-entry API, `accessConfig` on CreateCluster,
the creator bootstrap, `--enforce-iam` classification and `--persist`.
aws-auth, Fargate, add-ons and mode changes are not built. A cluster
started before this change is refused with a reason to recreate it.
Proven with aws-cli 1.40.33, kubectl (a View role reads and is `Forbidden`
to write; a role with no entry is `Unauthorized`; a deleted entry is
revoked in two seconds) and Terraform's `aws_eks_access_entry` and
`aws_eks_access_policy_association`, with a clean plan before and after a
restart.

**Storage: blob snapshots, and a narrow Copy Blob.** Snapshot Blob, reading
and deleting a snapshot, `include=snapshots` listings, the
`x-ms-delete-snapshots` rules (409 `SnapshotsPresent` without it) and a
`prevsnapshot` page diff all work, and survive a `--persist` restart. Copy
Blob copies a blob or snapshot within one account and finishes at once,
which is how a snapshot is restored. It also fixes a data-loss bug: any PUT
carrying `x-ms-copy-source` used to replace its destination with zero bytes
and answer 201; a missing source is now 404 `CannotVerifyCopySource` and
touches nothing. Before this, a snapshot read, a snapshot delete and
`--delete-snapshots only` all silently acted on the base blob. Proven with
az 2.90.0 and a new SNAPSHOTS check in the storage SDK harness.

**Storage: user delegation SAS and stored access policies.** Set Container
ACL used to answer 200 and keep nothing; it now stores up to five stored
access policies and the public access level, as Azure replaces both, so
azurerm's public-access change and the SDK's `set_container_access_policy`
work. A SAS naming `si` takes its permission and window from the policy,
and changing the policy revokes tokens already issued. Get User Delegation
Key issues a key to the bearer token's principal; a user delegation SAS is
verified against it and, under `--enforce-iam`, against that principal's
RBAC. Keys survive a `--persist` restart and an account-key regeneration.
The Storage Blob roles match their published definitions, and Storage Blob
Delegator is added. Proven with the Python SDK harness (new SAS check), `az
storage container policy` and azurerm. `az storage blob generate-sas
--as-user` mints the key and then fails client-side against Nimbus's
hostname; see the roadmap.

**Key Vault keys rotate.** A key's rotation policy is stored, persisted and
returned exactly as written; `POST /keys/{name}/rotate` makes a new current
version with the policy's expiry; and a sweep fires a `Rotate` action at
its `timeAfterCreate` or `timeBeforeExpiry` trigger, once per version.
`Notify` is stored and never fires. Proven with azurerm 4.81.0 (plan clean
after apply, after a `--persist` restart and after removing the block),
`az keyvault key rotation-policy` and `az keyvault key rotate`, and a new
ROTATION check in the Key Vault SDK harness (`azure-keyvault-keys` 4.12.0).
Rotate is its own data action now; it used to be authorized as a create.

**A bank-shaped design applies whole.** NovaBank IaC v1 -- 40 resources
across Postgres, Redis, API Management, Traffic Manager, Key Vault,
storage queues, Event Grid, five web apps and a queue-triggered function
app -- failed its first apply on eight Nimbus gaps. With them fixed it
applies, re-plans clean, survives a restart (plan still clean, a Key Vault
secret reads back, a queued message runs the function) and destroys to
nothing, in both us-a and eu-a.

- A Postgres flexible server answers 202 on create and update, never
  returns its password, and has a derived `fullyQualifiedDomainName`. No
  database runs: a query against it is a known gap.
- A Redis cache carries `hostName`, ports and `listKeys`; their absence
  panicked the provider.
- A Key Vault access-policy operation (`accessPolicies/add|replace|remove`)
  changes the vault it names, atomically.
- An ARM storage queue answers 200 and exists on the data plane.
- API Management answers its portal settings, `listSecrets`, URLs, and the
  soft-delete purge and restore.
- A Traffic Manager profile and its endpoints delete with 200, and the
  profile has a derived `fqdn`.
- A web site name-availability check answers; its absence panicked the
  provider on every web app create.
- An Event Grid topic carries its endpoint and access keys.

**The Key Vault challenge names a resource the vault's host ends with.** It
was Azure's `https://vault.azure.net`, which `azure-keyvault-secrets` refuses
for a vault at `{name}.vault.nimbus.localhost:4701`, so an unmodified
`SecretClient` could not use a Nimbus vault. It is now
`https://vault.nimbus.localhost:4701` (the vault suffix with our port, which
the SDK's match requires). azurerm and `az` re-proven unchanged.

**The test suite no longer litters the repository on Windows, and the fix
was to delete a platform fork rather than to spell a device differently.**
`devNull()` handed OpenSSH `UserKnownHostsFile=NUL` there -- the Windows
spelling of the `/dev/null` "remember nothing" idiom -- and `ssh.exe`
wrote a real file of that name in its working directory, which under
`go test` is the package directory. So five untracked `NUL` files appeared
after a run, a close-out `git status` could read them as real changes,
and the host keys were REMEMBERED between runs: the opposite of the
isolation the option was set for, and a reused ephemeral port with a new
host key is the one case `StrictHostKeyChecking=no` does not wave
through. Each run now gets an empty `known_hosts` under `t.TempDir()` on
every platform, by one code path, and `devNull()` is deleted from both
helpers so nothing can call it again -- the bug survived because the
Windows branch was only ever exercised by one CI leg. Three guards in
`internal/sshd/knownhosts_test.go`; the load-bearing one asserts a
REGULAR file, since `NUL` and `/dev/null` both `Stat` successfully as
devices, so it has teeth on all three legs. Measured on Windows 11 Home
with Go 1.27.4: `go test -count=1 ./...` passes, twice in a row, with no
file named after a reserved device anywhere in the tree and a clean
`git status`. Two notes in `CLAUDE.md`: `os.Stat("NUL")` succeeds whether
or not such a file exists, so a test has to list directory entries by
name; and the first version of the directory check diffed before against
after and PASSED against the bug, because the tests above it in the same
file had already made the file.

**CI proves the three guards by name now.** They matched neither the
`-run` pattern nor the name list of the workflow step that exists for
exactly this reason -- it re-runs the ssh tests with `-v` and greps
`--- PASS: <name>`, because a skipped test passes silently and both
helpers skip themselves where `ssh` is missing. So no leg had PROVABLY
exercised them, which undercut the point of the fix. Added to both, and
the step now shows all three passing against OpenSSH_10.2p1 on ubuntu and
OpenSSH_10.5p1 on macOS; Windows stays excluded from that step as before,
its `ssh.exe` being a different port of OpenSSH that the by-name claim has
never been measured against.

## 0.29.0 — 2026-12-02

**Milestone 28: the enterprise offline contract.** Four gaps where Nimbus
accepted something and then quietly did nothing with it, each found by a
real client rather than by reading -- the fourth while closing the
milestone out -- and the roadmap's "Later" sorted against the contract
the milestone is named for.

### A legacy filename could outvote the file that replaced it

`internal/fsname` percent-encodes an object key so a case-insensitive
filesystem cannot merge two keys into one file. `Decode` is a
percent-decoder, so a name written BEFORE that package existed decodes to
itself -- which is exactly what lets an old data directory load unchanged,
and exactly what lets two different paths decode to one key. The S3 store
recovers a key from its path, so a legacy `Readme.txt` and an encoded
`%52eadme.txt` arrived as two versions of one key **both carrying ordinal
-1**, meaning "unsuffixed, so current". There is no rule for two current
versions and the sort is stable, so the winner was whichever
`filepath.WalkDir` reached last -- lexical order, where `%` sorts before
`R`, so the LEGACY file won. Measured: one write, one restart, and the
store returned the copy that had been replaced, with the newer bytes still
on disk and nothing saying which was which.

The two cases want opposite things, which is why reconciling is the fix
and deleting only the cleanup. A legacy file WITH an encoded twin is stale
and is removed; one WITHOUT a twin is the only copy and is RENAMED, which
is the upgrade happening once while there is still no question which copy
is current. Leaving the second alone is what lets the first form later.
Decided on the whole relative path, so a legacy bucket DIRECTORY is covered
with no separate rule. A path that does not decode is left completely
alone -- that is a file somebody dropped in, which `datadir.ReportIgnored`
already names. Azure's blob store is immune and stays so: it reads a name
from its manifest and never recovers one from a path.

### A workspace had one way in, and it was not the documented one

A Log Analytics workspace was filled only by a container app's console,
so two of the three sources that are supposed to fill it recorded nothing
and a query against them came back EMPTY -- indistinguishable from
"nothing has been logged yet", the ordinary state of a workspace somebody
is looking at for the first time. All three fill one workspace now,
measured together on a live server: `ContainerLogV2` 5 rows from the AKS
add-on, `AzureActivity` 3 from a subscription-scope diagnostic setting,
and `CareLinkAudit_CL` 3 from Microsoft's own documented Data Collector
sample.

- **The HTTP Data Collector API** had no endpoint at all, though it is
  what a diagnostic setting, the AKS add-on and every script in
  Microsoft's samples use. Its signature signs the body's LENGTH and not
  its content, with the base64-DECODED shared key; the `Log-Type` is not
  signed, nor the api-version, nor the bytes. Verified rather than waved
  through, because the key is DERIVED from the workspace's resource id, so
  Nimbus holds the secret -- the SAS rule that an emulator can honestly
  verify what it issued and nothing else. A custom column's TYPE rides in
  its name's suffix (`_s`, `_d`, `_b`, `_t`), which is why a tutorial
  query says `Action_s` for a field sent as `Action`, and a name that
  already carries one is left alone or `Action_s_s` matches nothing.
- **A diagnostic setting was STORABLE from the start and routed nothing**,
  which is the worst of the three states: an apply succeeded, Terraform
  read it back cleanly, and the workspace it named stayed empty for ever
  while the configuration said the audit was ON. It is an ordinary ARM
  extension resource, so the generic path already handled its PUT, GET and
  DELETE with no hook. Nimbus's one platform log is the ARM control-plane
  request, so a setting at any scope collects those into `AzureActivity`.
  A GET is deliberately not collected -- Azure's activity log records
  management writes, and including reads would bury them under Terraform's
  own refresh.
- **The AKS monitoring add-on** reads pod output through the Kubernetes
  API rather than the node's log files, which exist only inside the k3s
  container and are rotated by the kubelet. `k3s.Engine.PodLogs` takes the
  route `kubectl logs` takes, so the bytes are ones a client can check for
  itself. `enabled: false` DECIDES, which is the mirror of the
  accepted-and-inert bug: reading the profile's mere existence would
  collect logs from a cluster whose configuration says it is not
  collecting them.

### Azure Functions: triggers that are not HTTP

An HTTP trigger needs no storage, which is why Milestone 20 could leave
`AzureWebJobsStorage` alone. Everything else is built ON storage.

- **Blob leases**, because a timer trigger is a distributed lock. It must
  fire ONCE however many host instances are running, so its listener takes
  a lease on a blob under `azure-webjobs-hosts/locks/` before it will
  start -- and with none it never started, reporting `Unsupported blob
  operation` from `AcquireLeaseAsync`, naming the HTTP verb rather than the
  lock. The lease DECIDES: a second acquire is `LeaseAlreadyPresent`, a
  renew or release with the wrong id is a mismatch, and a WRITE without
  the id is `LeaseIdMissing`. A finite lease expires on the clock, or a
  crashed holder stops the schedule for good; a write by the HOLDER keeps
  the lease, or a holder releases its own lock by using it; and a lease is
  persisted ON PROBATION. That last one was got wrong first and fixed by
  restarting and watching: shipped NOT persisted, by analogy with a
  Lambda's in-flight counter, which covered a restarted HOST and missed
  the case that happens -- with `--persist` the CONTAINER outlives the
  Nimbus process, so the holder is still running and renewing a lock the
  store forgot. The timer then stopped firing PERMANENTLY while the apply
  reported success. Restoring it verbatim is also wrong, since an infinite
  lease could never be reclaimed if its holder died meanwhile, so a loaded
  lease is held with its term restarted and capped at a minute: a live
  holder renews inside that, a dead one's lock frees itself.
- **A function app's connection string needed explicit endpoints.**
  azurerm composes it from the metadata document's storage suffix, which
  carries our port, giving `EndpointSuffix=storage.nimbus.localhost:4701`
  -- and the .NET client validates that suffix as a DNS NAME and refuses
  the colon, so the storage client never initialises. Nimbus rewrites the
  ADDRESSING into explicit per-service endpoints and nothing else, which
  is `links.go`'s rule that only an instruction to go somewhere may be
  fixed. Every app setting, not just that one, because a trigger names the
  setting its connection lives in.
- **A HEAD error must carry neither a Content-Length nor a Content-Type.**
  net/http suppresses a HEAD body and still computes the length the write
  would have produced, so a 404 promised 142 bytes of error XML and sent
  none; the .NET SDK threw `XmlException: Root element is missing`, naming
  neither HEAD nor storage nor the blob. Zeroing the length was not
  enough -- the parser branches on the content type. Narrowly: only where
  the handler set no length itself, because a successful blob HEAD is Get
  Blob Properties and reports the BLOB's size there.

Measured through real azurerm: the timer fires, the HTTP trigger still
answers, the host reports zero unhealthy components where
`AzureWebJobsStorage` was repeatedly unhealthy, the plan is clean and the
destroy leaves no container and no image. The example carries a `ticker`
function and CI asserts it fires and that no listener is retrying.

- **A queue trigger, and CI holds the timer to account across a
  restart.** The example gains `enqueue`, an HTTP function with a queue
  OUTPUT binding, and `queueproc`, a queue trigger -- so the message is
  written by the host's own SDK and read by a real listener, with no
  signing code anywhere. CI asserts it fires before and after the restart,
  and that after the restart the timer KEEPS firing with no refused renew:
  the exact bug that got through. Teeth-checked live against a binary with
  lease persistence removed -- the renew was refused
  `LeaseNotPresentWithLeaseOperation` and the assertion failed on its LOG
  half, because the timer still fired once more inside the window. A
  check that only counted fires would have passed against the bug.
- **A function app is restarted when its host exits.** Adding the queue
  trigger found it: with Nimbus stopped for about thirty seconds, the
  queue listener's storage calls failed six times and the host logged "An
  unhandled exception has occurred. Host is shutting down." -- then exited
  0, because App Service restarts the worker. Nimbus ran the container with
  no restart policy, so the app stayed Exited while Terraform read it back
  clean: the HTTP trigger stopped answering and the timer never fired
  again. `docker.RunOptions.Restart` is opt-in, `run.Service.RestartOnExit`
  puts `unless-stopped` on every replica, and only the function app asks.
  Measured after: Docker restarted the host, and after Nimbus came back the
  HTTP trigger answered in 7s, the queue fired in 3s and the timer was
  still firing 69s in. Nimbus's own stop and remove still win -- the
  destroy left no container and no image.

### Documentation that had stopped being true

- **Azure Functions run EMULATED on Apple Silicon now.** Milestone 21
  measured the emulated host faulting at 503 for ever, under QEMU and
  under Rosetta, and that was sound at the time -- CI passed the identical
  digest on amd64 two days earlier. Re-measured on the same Mac with a
  newer image (`sha256:5ba1aed559fb` then, `sha256:440baf2374e3` now) it
  applies, answers, fires a timer, plans clean and destroys clean. The
  image is still amd64-only, so the `--platform` fallback is unchanged.
  "An amd64 host is the requirement" had been copied into four places, one
  of them two paragraphs above `LIMITATIONS.md`'s own instruction to read
  a "cannot" there sceptically.
- **`az bicep install` does not need a shell without
  `REQUESTS_CA_BUNDLE`** -- it needs one without a bundle that trusts ONLY
  the Nimbus CA, which is a different claim, and `nimbus az register`
  writes a combined one. Measured both ways by a fetch that really leaves
  the machine: the combined bundle lists the versions, the Nimbus CA alone
  fails with `CERTIFICATE_VERIFY_FAILED`.
- An activity-feed entry ending "log EVENTS are not persisted" meant the
  journal, and collided with two correct entries, since "log events" has
  come to name CloudWatch's, which survive a restart.
- **`SSL_CERT_FILE` does not make Terraform trust Nimbus on macOS**, and
  `docs/TROUBLESHOOTING.md` said it did. Measured with a fresh CA: azurerm
  refused it with the variable set, and applied once the keychain-trusted
  CA was used. Linux, where CI relies on it, is unchanged.
- **The README said 53 spec-modelled Azure types**; `docs/RESOURCES.md`,
  which is pinned to the type tables, lists 56. The README number is now
  tested against the reference.

### "Later" sorted against the contract

The roadmap's head now states the contract -- offline always; coverage
follows the study designs; Terraform tells the truth across a restart; a
bounded intake for a missing type; docs that match reality -- and "Later"
is three subsections instead of one mixed list. All 64 entries the triage
classified are filed: 37 under Shipped, 20 Known limits, 11 under Intake,
one pair merged and nothing dropped. Every residual gap inside a shipped
entry is listed under Intake so striking an entry cannot lose one, and
Intake is built only when a study design needs it. The three counts are
tested against the subsections. Three more stale claims went while filing:
"no non-HTTP triggers" in the entry that says they work, "no lifecycle
rule expires a noncurrent version" against an S3 sweep that does, and two
Milestone 28 fixes dated to 0.28.0.

## 0.28.0 — 2026-12-02

**Milestone 27: registry credentials decide.** The Pod Identity Webhook
and the PKCS#12 certificate secret are the supporting pieces. (Named here
in Milestone 28: the release shipped without a number, which is what let
the roadmap and this file disagree about whether M27 existed. The minor
version has tracked the milestone with a +1 offset since 0.25.0, which
was a release of backlog items rather than a milestone -- so 0.26.0 is
M25, 0.27.0 is M26 and this is M27.)

**The registry realm probe is cheap now, which is what makes it
reliable.** It read `docker info`, which takes 2.4s because it
interrogates the daemon for everything it knows; on a loaded CI runner
that timed out, and a timed-out probe fell back to the very hostname the
probe exists to avoid -- silently, with the failure surfacing much later
as a `docker login` error naming a host. Caught because `azure-app` passed
twice and then failed identically on unchanged code. It reads `docker
version` instead, 0.1s, whose `Server.Platform.Name` is the explicit
product name rather than the host OS, with `info` kept as a fallback for
an older daemon. The bridge gateway is read with a range rather than an
index, because an index over an empty IPAM config is a template error, and
an Engine host where no gateway can be found now says so instead of
leaving a registry nothing can log in to.

**A startup could delete the write it was racing.** `load` removes stale
`.tmp` files -- the right cleanup for a temporary left by a killed process
-- and `reattach` runs it in a goroutine, so on a loaded machine it lands
between a flush's write and its rename and deletes the file being written.
The rename then fails naming a path that no longer exists, and the records
are lost. Both AWS stores that persist beside a resource had it, stream
records and log events; GCP's and Azure's equivalents do not, because they
load from `New` before any flusher exists. The window is there because the
write is deliberately outside the data lock, so closing it takes a second
mutex held across the whole of both operations. Found on the macOS CI leg
and reproduced with concurrent copies, six of eight failing, where 200
sequential runs all passed.

**A subnet the network view cannot place is now drawn, on the orphan
strip.** It used to be drawn nowhere at all -- not inside a network, not on
the strip, because subnets and networks were excluded from it outright --
while the topology view's rule is the opposite. "Do not guess which network
was meant" and "do not show it" had been treated as one claim and are two:
an orphan card invents no container, so it honours the first while still
saying the subnet exists. The exclusion now applies only to a subnet some
network really claimed, which is why this changes live behaviour and not
just the plan overlay, and is why it had been recorded in the roadmap
rather than fixed in passing. The card's tooltip says which kind of orphan
it is, since "not attached to any subnet" is false of a subnet.

**The registry token realm is probed, not assumed.** The realm is fetched
by the Docker daemon, which sits in a VM on Docker Desktop and on this
machine on Docker Engine -- so `host.docker.internal`, measured as the only
name reaching the host from Desktop's VM, does not resolve at all on
Engine, where the daemon is an ordinary host process and there is no
`--add-host` for one. CI caught it: `docker login` failed with "lookup
host.docker.internal on 127.0.0.53:53: no such host". The realm has two
consumers in different network positions -- the daemon, and containerd
inside the k3s node -- and the bridge gateway satisfies both on Engine, so
that is what Engine gets, discovered rather than hard-coded. Desktop is
unchanged, and anything unreadable falls back to the previous name.

**A pod that declares nothing gets AWS credentials.** Nimbus runs the EKS
Pod Identity Webhook: a `MutatingWebhookConfiguration` registered in each
EKS cluster as it becomes ready, injecting the projected-token volume, its
mount and `AWS_ROLE_ARN`, `AWS_WEB_IDENTITY_TOKEN_FILE` and
`AWS_STS_REGIONAL_ENDPOINTS` into any pod whose service account carries the
`eks.amazonaws.com/role-arn` annotation. IRSA already worked for a pod that
declared all of it itself; what was missing was the convenience a module
copied from a real cluster depends on. Both paths are now exercised by
`examples/terraform/aws-irsa/verify.sh`, the hand-written pod serving as
the control.

Three things the live cluster settled rather than the documentation. The
webhook APPENDS to the pod's volume list and never creates it, because
Kubernetes' own service-account admission plugin has already added
`kube-api-access-*` before any webhook sees the pod. An `AWS_ROLE_ARN` a
container already has is left alone, as real EKS leaves it -- otherwise a
pod written before the webhook existed would silently begin assuming a
different role. And the registration cannot happen at startup, because a
`MutatingWebhookConfiguration` is an object in a cluster that does not
exist yet; a failure to register is published to the bus and does not fail
the cluster, since IRSA without the webhook is still IRSA.

Also: `kubectl wait --for=condition=Ready` on a pod that runs to completion
can expire on a pod that did exactly what it was asked, having reached
`Succeeded` without ever being observed Ready. The example had that race
from the start and had only been winning it.

**The container registry's credentials decide.** ACR ran `registry:2` open:
`listCredentials` returned values nothing checked, so an imagePullSecret
built from them worked because anything would have. The registry now runs
with `REGISTRY_AUTH=token` against a realm Nimbus serves, verifying RS256
JWTs signed with the process signing key and chained to a certificate it
issues itself. An anonymous pull is refused, a wrong password is refused,
and `docker login` with either of the account's two passwords succeeds.
The `azure-app` example logs in before pushing, as `az acr login` does, and
the AKS mirror carries the credential into containerd both ways k3s reads
one. With no signing key the registry still runs open, so nothing that
worked stops working.

The realm is a second, plain-HTTP Azure listener on `--azure-http-port`
(4705), mirroring the extra TLS listener AWS runs for its OIDC issuer.
Three measurements force that: neither the Docker daemon nor k3s's
containerd trusts the Nimbus CA, and the daemon's VM can reach a host
process only at `host.docker.internal` — not at `localhost`, not at the
bridge gateway.

**A certificate's secret is a real PKCS#12.** `internal/pkcs12` is a PFX
encoder written from the standard library's own primitives, and the secret
under a Key Vault certificate now carries what `application/x-pkcs12` means:
a base64 PFX with an empty password, holding the certificate plaintext and
the private key under PBES2 (PBKDF2-HMAC-SHA256 + AES-256-CBC), MAC'd with
HMAC-SHA256. A policy that explicitly asks for `application/x-pem-file`
still gets PEM. Verified with openssl 4.1.0 against a PFX the live endpoint
served: the MAC verifies with an empty password, `-clcerts` yields the
certificate, `-nocerts` yields the key, and the two are a pair.

Three things this cost, each worse than the feature:

- The note claiming it was impossible said "the standard library has no
  PKCS#12 encoder". It has no encoder PACKAGE, which is a different claim.
- The correction to that note named `crypto/pbkdf2`, which arrived in Go
  1.24 while this module's floor is `go 1.22` and CI has a job pinned to it.
  PBKDF2 is hand-written and checked against RFC 6070's vectors.
- `asn1.RawValue{FullBytes: ...}` silently bypasses an
  `asn1:"tag:0,explicit"` struct tag, so the `[0]` wrapper never appeared
  and openssl refused the file naming a PKCS#7 field rather than the tag.
- A PFX with no `localKeyId` read as working — `-info` printed both bags —
  while `-clcerts`, the canonical TLS load, found no certificate at all.

## 0.27.0 — 2026-12-01

**Milestone 26: GCP speaks OAuth, and the signature decides.** The last
credential in the project that was taken purely on faith now decides
something.

- **A service-account key, issued by Nimbus.**
  `serviceAccounts/{email}/keys:create` returns a complete key file whose
  `token_uri` points back at Nimbus — which is the entire mechanism, since
  `google-auth` requires that field and posts the JWT-bearer flow to
  whatever it names. There is no OAuth endpoint override in any client and
  none is needed. Only the public half is kept, as real GCP does.
- **A token endpoint that verifies.** The assertion's RS256 signature is
  checked against that public half, so a key Nimbus did not issue is
  refused with `invalid_grant`. The expiry and the issuer are checked too;
  `aud` deliberately is not, because gcloud and the Terraform provider send
  different values for it. `alg: none` is refused by name.
- **An opaque `ya29.` access token** that resolves to its service account,
  so with `--enforce-iam` the credential decides who you are and the policy
  decides what you may do. An unrecognised token holds no bindings rather
  than becoming the unrestricted default.
- **The GCE metadata server mints tokens**, so code inside a Nimbus
  instance authenticates with no key file: `.../service-accounts/default/`
  answers `token`, `identity`, `email`, `scopes` and `aliases`. An identity
  token is signed for real and verifies against the JWKS at
  `/oauth2/v3/certs`. `metadata.go` has said since Milestone 11 that none
  of this existed.
- **`examples/terraform/gcp-oauth`**, with a `verify.sh` that runs real
  gcloud: the key authenticates, a `compute.viewer` token lists networks
  and cannot create one, and a forged key is refused. The `gcp-instance`
  example gained a service account, which is what makes its metadata token
  endpoint answer, and CI proves both on Linux.
- A fourth exception to GCP's derivable permission names:
  `iam.serviceAccountKeys.*`, not `iam.keys.*`.

Not implemented, and `docs/ROADMAP.md` says why: `gcloud auth login`,
scope enforcement, impersonation and workload identity federation.

## 0.26.0 — 2026-11-25

**Milestone 25: EKS OIDC and IRSA.** A pod gets AWS credentials from its
Kubernetes service account, and nothing about it is taken on faith -- this
is the one call in Nimbus where a signature genuinely decides. Proven end
to end: the pod reports its role, reads the bucket the role grants, and is
refused the one it does not.

- **An EKS cluster has an OIDC issuer**, served over TLS on a listener of
  its own (`--aws-tls-port`, default 4704) because `data.tls_certificate`
  — which every EKS Terraform module runs against the issuer — refuses an
  `http://` URL outright. The same AWS handler answers on both, so S3 and
  STS are reachable over TLS as a side effect. Nimbus holds an RSA
  service-account signing key and publishes the public half as the
  issuer's JWKS; it is the first key here whose signature will genuinely
  decide something.
- **`aws_iam_openid_connect_provider`**, the resource every IRSA module
  creates. Its ARN is AWS's own derivation — the url with its scheme
  stripped — because a role's trust policy names it as its `Federated`
  principal and the two have to be writable in one plan. The issuer is
  normalised before it is compared, so a url sent with or without the
  scheme and with or without a trailing slash is one provider.
- **`Federated` principals and `<issuer>:sub`/`:aud` conditions** in a
  trust policy, both of which used to be refused by name. The condition
  key can never be in the supported-key table, because the key name
  contains the issuer; it is recognised structurally instead, narrowly
  enough that an ordinary mistyped key is still refused rather than
  silently accepted and never matched.
- **`sts:AssumeRoleWithWebIdentity`**: a pod presents its projected
  service-account token and gets credentials for a role. The token's
  RS256 signature is verified against the published key, so this is the
  one call here where a signature genuinely decides. It arrives UNSIGNED
  — the token is the credential — which needed a dispatch rule of its
  own, since an unsigned request otherwise routes to S3. Every way a
  token can be wrong is refused for its own reason, `alg: none`
  included.
- **A cluster signs with that key.** The k3s API server is given the
  signing key, the verify keys and its own per-cluster issuer, so a
  token it mints verifies against the JWKS Nimbus serves. Two ordering
  bugs were found writing the test for it: the key used to be supplied
  after the arguments that point a cluster at it were built, so no
  cluster would have received them.
- **`examples/terraform/aws-irsa`**, with a `verify.sh` that runs a real
  pod. The role trusts one service account by `sub` and grants one
  bucket; the second bucket is there to be refused. CI runs it with
  `--enforce-iam` on, because without that the refusal is a formality.
- Nimbus does not run the EKS Pod Identity Webhook, so the pod spec
  carries what real EKS would inject. See `docs/ROADMAP.md`.

## 0.25.0 — 2026-11-25

Fourteen deferred items from the roadmap's "Later", worked through a tier
at a time. No new milestone: this is the backlog, and most of it turned
out to be **a setting that round-tripped cleanly and did nothing**, or a
sub-resource whose polite failure a client read as an answer.

Three of the listed items were closed by DECIDING rather than coding, and
the reasoning is in `docs/ROADMAP.md` so it is not re-litigated: bundling
more AWS managed policies (no configuration asks for one, and transcribing
unverifiable documents is the drift this project warns about), persisting
multipart uploads across a restart (losing one costs a client a retry it
already performs), and the cluster watcher's poll interval. Registry
authentication was skipped on the owner's call, with the blocker measured:
`registry:2`'s htpasswd auth is bcrypt-only and Go's standard library has
no bcrypt.

- **A presigned URL's expiry is enforced, and its identity is honoured.**
  Both were missing and either one alone made presigning useless locally:
  a URL minted with `--expires-in 1` still served its object minutes
  later, and `AWSAccessKeyId` — SigV2's spelling, which is what
  `aws s3 presign` emits under aws-cli 1.x — was not read at all, so a
  presigned request resolved to **anonymous**, throwing away the authority
  of whoever signed it. An expired URL is now refused with S3's own
  `AccessDenied` / "Request has expired", quoting both times, in the SigV2
  and the SigV4 form; the key names the principal whose permissions are
  checked. Enforced whether or not `--enforce-iam` is on, as a storage SAS
  is on the Azure side, because a presigned URL needs no principal and so
  has no root fallback to land in. The signature itself is still not
  verified — Nimbus holds no secret for a base credential — and
  `docs/ROADMAP.md` says so, with the one case that could be.
- **A pending subnet is drawn inside its pending network.** The plan does
  not say so the obvious way: a subnet's `vpc_id` is unknown exactly as its
  own id is, because the network does not exist yet either. It keeps the
  relationship in its `configuration` section as a Terraform address
  instead, which the overlay now carries — addresses rather than
  per-provider field names, so it works for every provider without a table.
- **The plan overlay works for GCP, which it never had.** Every `google_*`
  type was missing from its tables, so a loaded plan drew each pending change
  as a bare Terraform address with no badge and no place on the graph — and
  nothing failed, because an unmapped change still draws. Eight AWS and six
  Azure types the examples use were missing too. A test now reads the
  examples' own `.tf` files, so a type nobody considered fails rather than
  drifting. A pending create in AWS or GCP is also parented to the cloud's
  root — an account, a project — instead of floating beside the graph, since
  neither cloud has a resource group to sit under.
- **ARM deployments work at subscription scope.** `az deployment sub create`
  reached Nimbus already — the path parsed and the hook fired — and failed on
  `ParentResourceNotFound: Parent resource '/subscriptions/.../resourceGroups/'
  not found`, because every template resource's ID was built on a resource
  group that was not there. A deployment's scope now comes from its own path
  (not from the template's `$schema`, which says what the author intended
  rather than what ARM was asked to do): at subscription scope IDs hang off
  the subscription, `deployment().location` comes from the request's
  top-level `location`, and `resourceGroup()` is refused by name at submit
  time. A resource group's ID has no `providers` segment, which is the one
  place the generic builder is wrong and the type a subscription deployment
  most often creates. `az deployment sub list` no longer reports
  resource-group deployments.
- **A failed Azure provision records its reason on the RESOURCE**, not only
  on the operation. `az deployment ... show` reads the resource, so a
  failure it could see said nothing but "Failed"; real ARM puts it in
  `properties.error`. Found by a test whose own failure message read
  "the deployment failed: &lt;nil&gt;".
- **CloudWatch filter patterns are a language, not a substring.** Required
  terms, `?optional`, `-excluded` and quoted phrases all work, case-sensitively
  as CloudWatch is — the opposite of KQL's `contains` on the Azure side. The
  two forms Nimbus does not implement are refused by name: a JSON pattern
  compared literally against each message matched nothing and returned EMPTY,
  which is indistinguishable from "nothing has been logged yet". Retention
  policies are applied too, though nothing expires in a short session since
  the smallest retention is a day.
- **`nimbus az register` writes a CA bundle that trusts Nimbus *and* the
  internet.** `REQUESTS_CA_BUNDLE` replaces the trust store rather than
  adding to it, so while it pointed at the Nimbus CA alone `az` could not
  reach any real host and `az bicep install` failed with an SSL error that
  blamed the network. The combined bundle keeps the CAs `az` already
  trusted. Measured both ways against pypi.org.
- **S3 lifecycle rules work, and the apply used to FAIL.** `?lifecycle` fell
  through the bucket-config switch with no case at all, so a PUT was accepted
  and discarded — and because `aws_s3_bucket_lifecycle_configuration` polls
  for what it wrote, the apply failed after two minutes with
  `couldn't find resource (21 retries)`. The rules are stored, served and
  swept now. Two things the provider needs that are not obvious: it compares
  with **`reflect.DeepEqual` against the structs it sent**, so the rules are
  echoed back BYTE-FOR-BYTE rather than rebuilt (a nil pointer where it sent
  an empty string never matches), and it checks
  `TransitionDefaultMinimumObjectSize` **first**, which S3 returns in a
  header. Nothing expires in a session you are watching, because S3's own
  minimum is a day — said plainly rather than implied.
- **A nested ARM deployment's outputs reach the outer template.** The
  resources always worked — a nested deployment is an ordinary
  `Microsoft.Resources/deployments` resource going through the same PUT — so
  what was missing was the half that makes nesting worth doing:
  `reference('inner').outputs.x.value` needed `reference()` to accept a bare
  NAME (ARM resolves one within the template, and it is the documented way to
  read nested outputs), and the outer deployment to WAIT, since a nested
  deployment's PUT answers while it is still provisioning.
- **DynamoDB TTL expires items.** `UpdateTimeToLive` round-tripped as a
  setting and nothing ever expired. A background sweeper takes them now, and
  the removal reaches the table's stream as an ordinary REMOVE stamped with
  the service principal — which is the only thing distinguishing an expiry
  from a client's own delete, and the whole basis of the archive-what-expired
  pattern. Reads are deliberately not filtered: that is DynamoDB's own model,
  and filtering would make an item vanish with no record of it going.
  **The Streams API and the Lambda event spell that identity differently** —
  `PrincipalId`/`Type` against `principalId`/`type` — and each client finds
  nothing in the other's: with lowercase keys `aws dynamodbstreams
  get-records` reported an empty object.
- **A DynamoDB stream invokes a Lambda.** `aws_lambda_event_source_mapping`
  is the poller between the two halves this project had built separately —
  and it is a poller, which is the part people get wrong: a function does
  not subscribe to anything, so batch size and starting position configure
  the MAPPING and a function with no mapping is never called however much
  is written to the table. An event source Nimbus cannot poll is refused by
  name rather than accepted and never fired. A handler that threw is a
  FAILED batch, retried and then skipped, where real Lambda blocks the
  shard until the records expire — stated in `LastProcessingResult` rather
  than silent.
- **DynamoDB has streams.** `StreamSpecification` round-tripped as a setting
  and nothing recorded a thing. Every write to a stream-enabled table is now
  appended as an INSERT, MODIFY or REMOVE carrying the item's keys and
  whichever images `StreamViewType` asks for, `LatestStreamArn` and
  `LatestStreamLabel` are on the table description (so `stream_arn` reaches
  Terraform state), and `aws dynamodbstreams` reads it all back. One shard
  per table — which gives a total order, more than real DynamoDB promises.
  An iterator type nobody implemented is refused rather than defaulted,
  because a cursor that silently started somewhere else makes a consumer
  miss records or replay them and neither looks like an error. There is no
  event source mapping, so nothing invokes a function from a stream: you
  read it yourself.
- **Lambda publishes versions and has aliases.** `publish = true` and
  `aws_lambda_alias` are ordinary provider resources and neither could
  apply. A published version is an immutable snapshot of the configuration
  AND the code: proved by changing the handler, re-applying, and watching
  version 1 answer with the old code while `$LATEST` answered with the new.
  An alias carries a qualified ARN of its own, which is what makes "may
  invoke prod but not `$LATEST`" a policy somebody can write — so a
  qualified invoke is classified against that ARN. A version's container
  starts on the first invoke rather than at publish time, and a weighted
  alias really splits — ignoring the weights would send every request one
  way while the configuration said otherwise, which a client reads as an
  answer about its canary. **`publish = true`
  does not call PublishVersion**: the provider sends `"Publish": true` in
  the CreateFunction body and only uses the endpoint on an update, so
  implementing the endpoint alone left it reporting version `$LATEST` with
  nothing erroring.
- **Object versioning is a history in BOTH clouds, and the two models are
  genuinely different.** `?versioning` and `versioning.enabled` each
  round-tripped as a setting and did nothing: every write overwrote. Now an
  overwrite keeps what it replaced, a deleted object's history survives, an
  old version is readable by id, and a bucket is not empty while any of it
  is left — which is what the providers' `force_destroy` depends on. S3
  lays a delete MARKER over the history as a new version, so removing the
  marker undeletes; Cloud Storage has no marker and ARCHIVES the live
  generation with `timeDeleted` instead, so there is nothing to remove and
  nothing to undelete. A bucket that never had versioning is unchanged in
  both, down to S3's absent `x-amz-version-id`, and a data directory
  written before this loads unchanged. `s3:GetObjectVersion` and
  `s3:DeleteObjectVersion` are classified separately, as real AWS requires.
- **A GCP role may not grant `setIamPolicy` by accident.** Four bundled
  roles were expressed as wildcards broad enough to hand out the single
  worst permission to be loose about. `roles/cloudfunctions.developer` and
  `roles/cloudfunctions.viewer` are corrected against Google's published
  lists, and `TestNoBundledRoleGrantsIAMByAccident` asks through the
  production evaluator so the catalogue cannot drift back.

## 0.24.0 — 2026-11-25

Milestone 24: GCP runs code, so **all three clouds do** — and none of them
the same way.

- **`google_cloudfunctions2_function` did nothing at all.** Gen 2 now
  applies, `curl` of its URL returns what the handler returned, the plan
  afterwards is clean, it survives a restart still answering, and the
  destroy leaves no container and no image. Built from the source archive
  on `internal/engines/run`, which needed **no change**: the Functions
  Framework is an ordinary HTTP server reading `$PORT`, and that is the
  whole of that engine's contract.
- **The three clouds' three answers**, which is most of why this project
  exists. Lambda mounts the code into a vendor image that already ships
  the Runtime Interface Emulator. Azure Functions needs a .NET host that
  negotiates with a language worker over gRPC, and finds nothing in a
  bind mount — the code must be baked in. Cloud Functions' contract is a
  library the code brings. The third asks the least of the platform, and
  is the only one that runs on arm64.
- **`gcloud functions deploy --gen2` works too**, and needed four
  endpoints the Terraform provider never asks for — a runtime catalogue
  built from the same table the deploy uses, `functions:generateUploadUrl`
  for gcloud's own source route, and **two pre-flight APIs that were
  silently reaching the real Google**. Service Usage and Cloud Build are
  not emulated; `nimbus gcp register` points them at Nimbus so nothing
  leaves the machine, and anything beyond the pre-flight is refused by
  name. Verified: 15 requests, every one to localhost.
- **Gen 1 is not emulated**, and says so. Its list answers empty, because
  `gcloud functions list` reads the v1 and v2 lists and merges them and a
  404 there printed an error beside a listing that had worked. A gen 1
  deploy is refused naming Gen 2.
- **The source archive carries its dependencies**, installed by one
  documented `pip install --target` step, because real Cloud Functions
  installs `requirements.txt` during a remote build and a remote build is
  the one thing an offline emulator cannot have.
- **An image leaked after a restart.** A reattached service cannot know
  its image was built, so the plugin removes it by its derived tag — which
  Azure's function app already did. Found by running the restart
  criterion, not by reading.
- **New example** `examples/terraform/gcp-functions`, a badge in
  `types-gcp.js`, and a CI job driving the example with Terraform and then
  with gcloud.

## 0.23.0 — 2026-11-24

Three milestones in one release. The minor version tracks the milestone
number here — 0.20.0 was Milestone 20 — so 0.21.0 and 0.22.0 do not
exist as releases: Milestone 21 verified the Windows-driven work on
Apple Silicon and Milestone 22 added SAS enforcement, and neither was
cut at the time.

### Milestone 23: a Key Vault that does cryptography, not just storage

- **`azurerm_key_vault_key` and `azurerm_key_vault_certificate` could not
  be applied at all.** Keys, certificates, `storage` and `rng` all
  answered 501, so the half of Key Vault that is about *cryptography*
  rather than *storage* was absent. Both resources now apply, plan clean
  and destroy, and `az keyvault key create/show/list/sign/verify` and
  `az keyvault certificate create/show` work.
- **The private half never leaves, and that is asserted rather than
  hoped for.** A test walks every response body a key can produce —
  bundle, list, versions, crypto result, patch, delete, recycle bin — at
  any depth, for the private JWK members RFC 7518 names. A signature the
  vault makes is verified with `crypto` against the public key the vault
  *published*, and the vault decrypts what that same published key
  encrypted. All of it with `crypto/rsa`, `crypto/ecdsa` and
  `crypto/x509` — no dependency, no network.
- **The full RSA operation set**, not just sign/verify: sign, verify,
  encrypt, decrypt, wrapKey and unwrapKey. azurerm's `key_opts` asks for
  all six and Nimbus returns them in `key_ops`, so refusing four would
  have been a vault lying about itself. EC keys sign and verify and
  cannot encrypt — arithmetic, not a gap, and the refusal says so.
- **A certificate is three objects under one name**: the certificate, a
  key whose private half never leaves, and a secret carrying the whole
  thing for a TLS stack. Creating one writes all three, deleting takes
  all three, recovering restores all three.
- **Two clients were needed and they found different bugs.** Three faults
  were invisible to Terraform: a key *list* entry keeps `kid` flat where
  a bundle nests the JWK under `key` (azurerm never lists keys), a
  certificate create must answer **202** and not 200 (azurerm tolerates
  200), and the sign/verify round trip, which azurerm never performs.
- **An authorization bug this milestone activated is fixed.**
  `DataActionFor` returned `certificatecontacts/read` for *every* path
  under `/certificates`, so a certificate create would have been
  authorized by whatever could read a contact list. Contacts keeps its
  permissive action deliberately — a 403 there crashes azurerm's Key
  Vault client.
- **Three built-in roles**, transcribed from Microsoft's published
  definitions: Key Vault Crypto Officer, Crypto User and Certificates
  Officer. Crypto User may *use* a key and not manage one, which is the
  least-privilege case the data-action axis exists to express.
- **Refused by name rather than approximated**: key import, HSM key
  types, the P-256K curve, rotation policies, backup, and any certificate
  issuer other than `Self`. A certificate's secret reports
  `application/x-pem-file` rather than claiming the PKCS#12 its policy
  asks for, because the standard library has no PKCS#12 encoder — a
  stated divergence that azurerm never sees, since it does not read the
  secret.
- **New example** `examples/terraform/azure-keyvault`, and a CI job
  driving it with both Terraform and `az`.

### Milestone 22: an Azure Shared Access Signature now decides

- **A SAS was accepted on shape alone.** `Authenticate` checked that
  `sig`, `se` and `sp` were *present* and let the request through —
  nothing verified the signature, enforced the expiry, or compared `sp`
  against the operation being attempted. Shared Key, the one scheme that
  carries no identity at all, was the only one verified properly. All of
  it decides now: the signature against both account keys, the `se`/`st`
  window, `sp` against the operation, `sr`/`ss`/`srt` against what the
  request addresses, and `sip`/`spr` against the caller's address and
  transport. Every refusal names what was wrong — a bad signature quotes
  the string-to-sign and the layout it used, an expired token says when it
  expired, and a missing permission names the letter.
- **Enforced unconditionally**, not behind `--enforce-iam`, unlike the
  three identity-policy languages: a SAS needs no principal so there is no
  "unmapped caller is unrestricted" fallback for it to land in, real Azure
  has no mode in which a SAS does not decide, and nothing else in the
  repository generates one — so the blast radius was measured at zero.
- **Three string-to-sign layouts, measured rather than read.** Microsoft
  documents none for the `sv` that `az` 2.90.0 sends, so a token signed
  with a key we chose became the oracle: each layout was confirmed offline
  by reproducing the client's own signature. The three tokens are test
  fixtures. It mattered — `az` sends `sv=2026-04-06` (16 fields), while
  azurerm sends `2022-11-02` for an account SAS and **`2018-11-09`, which
  is 15 fields, for a container SAS**. Supporting only what `az` emits
  would have refused a token the Terraform provider generates by default.
- **A container's public access level decides, for the first time.**
  `PublicAccess` had been stored, persisted, listed and echoed back as
  `x-ms-blob-public-access` since the blob service was built and read in
  no decision, so every anonymous request to a *private* container was
  served. `blob` now permits reading a known name and not listing;
  `container` permits both; anonymous is read-only either way. A private
  container and an absent one answer identically — 404, naming neither —
  because a distinguishable refusal is enough to enumerate container
  names.
- **A SAS whose signature cannot be decoded is no longer treated as
  anonymous.** `URL.Query()` discards its parse error, so a malformed
  percent-escape in `sig` made the parameter vanish and the request
  present as having no credentials — answering 404 "the specified resource
  does not exist" for what was really a corrupt token. Presence is read
  from the raw query now.
- **What is not implemented is refused by name**, not attempted: a user
  delegation SAS, a stored access policy (`si`), `sr=d`, a service version
  older than `2015-04-05`, and a *service* SAS for queue, table or file.
  An *account* SAS covers every service.
- **New example** `examples/terraform/azure-storage-sas`, with both kinds
  of token generated client-side by the provider, and ten CI probes that
  assert the status *and* the reason.
- Corrects a Milestone 17 note that was right about Shared Key and had
  been read as a claim about the whole storage data plane. Both halves are
  kept in `CLAUDE.md`, because the way it went wrong is the lesson.

### Milestone 21: everything Milestones 18 to 20 built on one Windows machine, run on Apple Silicon

- **Nimbus could not build an image on arm64.**
  `mcr.microsoft.com/azure-functions/python` has no arm64 build, and it is
  the only image Nimbus pulls that does not. A pull or build with no native
  manifest now retries under `linux/amd64`. Azure Functions still does not
  run under emulation — the host faults and stays at 503 — so an amd64
  host remains the requirement, and `docs/TROUBLESHOOTING.md` says so.
  Rosetta was tried and does not help — it changes the failure without
  fixing it — so that is recorded too, to save the next person the
  afternoon.
- **A failed `docker build` reported `Dockerfile:3` and nothing else**, on
  every platform: the helper kept only the first line of the output while
  BuildKit prints the cause last.
- **The readiness probe accepted a 503 that means "not ready"**, which is
  how an emulated function app reported a successful apply and then served
  nothing. Opt-in per service, so an ordinary one is unchanged.
- Verified on macOS: all 19 Terraform examples apply, plan clean and
  destroy leaving no containers; `examples/multicloud` brings up three
  clusters; a Lambda redeploys with changed code; a container reaches all
  three clouds with Azure over its real data-plane hostname, TLS verified.

**A Lambda's code is mounted read-only, as it is in real AWS**, which fixes
a bug that made redeploying a function impossible on Linux. The container
runs as root, so a Python handler's first import left `__pycache__` owned
by root in the code directory, and the ordinary user Nimbus runs as could
not then remove it: `terraform apply` after editing a handler failed with
`unlinkat .../app.cpython-312.pyc: permission denied`, and the `destroy`
before it had already failed silently, because that error was discarded.

Real Lambda's `/var/task` is read-only — only `/tmp` is writable — so this
removes the cause rather than cleaning up after it. `RemoveCode` reports
what it could not delete instead of discarding it, and a directory
poisoned before this change now produces an error that says how to clear
it.

Windows and macOS never saw this, because Docker Desktop presents a bind
mount permissively. CI never saw it because no job had ever deployed the
same function twice: every one applies, invokes and destroys once.
`TestRedeployingAFunctionThatHasRunSucceeds` is that sequence, and it
fails on Linux without the fix.

**Code in one cloud can reach a service in another, and now the real SDKs
can too.** `docs/CROSS-CLOUD.md` is the measured write-up: five vantage
points — a Lambda, an Azure Function App, a Cloud Run service, an EC2
instance and an EKS pod — against ten targets in all three clouds, 49 of
49, with the Azure legs using the real data-plane hostname and a verified
certificate. Proven with `boto3`, `azure-storage-blob`,
`google-cloud-storage` and, in a second language, `@aws-sdk/client-dynamodb`
and `@azure/storage-blob`.

Two things had to be fixed to get there.

**Every container Nimbus starts now resolves Azure's addressable data
planes and trusts the CA in front of them.** A blob URL is
`{account}.blob.storage.nimbus.localhost`, built by the SDK from the
account name, and nested `*.localhost` resolves to `127.0.0.1` — which
inside a container is the container. So the real Azure SDK could not reach
blob storage from a Lambda or a Container App at all; a pod could be fixed
by hand with `hostAliases`, and nothing else could, because Nimbus builds
the `docker run` command line. `docker.SetHostExtras` is a process-wide
provider consulted before every run, rather than a field each cloud would
have to remember, and `azure.DataPlaneHosts` supplies the concrete names.
The CA is mounted at `/etc/nimbus/nimbus-ca.pem` in the same change,
because fixing only the hostname moves the failure from "cannot resolve"
to "certificate verify failed".

**A GCP URL that a client FOLLOWS is built from the host the request came
in on.** An endpoint override could not help here: `google-cloud-storage`
uploaded fine, because it composes that URL itself, and then followed
`mediaLink` to `localhost:4703` and was refused. Identity links are left
alone — a Compute self link is a store id, and a per-request value would
make one resource into two — so Terraform keeps reading the configured
address and sees no diff.

Also fixed: a PATCH may now create a site config (`Hook.PatchCreates`),
which azurerm needs when it updates a function app.
`internal/azure/functionapp_arm_test.go` had **never compiled** — Go reads
a trailing `_arm` as the GOARCH suffix — so eight tests were silently
excluded on every machine and all three CI legs;
`TestNoGoFileIsExcludedFromTheBuild` now asks `go list` directly.

## 0.20.0 — 2026-11-18

Milestone 20: Azure Functions. Azure runs a function now, which was the
last thing it could not do.

    curl -k "https://fn-nimbus.azurewebsites.nimbus.localhost:4701/api/hello?name=nimbus"
    hello nimbus from azure functions

The host is Microsoft's own image, so the programming model is the real
one. `terraform apply` of an `azurerm_linux_function_app` with
`zip_deploy_file` completes, the plan after it is clean, the app survives
a restart, and the destroy leaves no container and no built image while
keeping the shared base image. `examples/terraform/azure-functions` is the
worked example and CI drives all of it on Linux.

**Nimbus builds an image per deployment**, which is the whole shape of
this milestone. The feasibility study found that the Functions host
reports "0 functions found" when the code is bind-mounted and loads them
from an identical tree baked in with a `COPY` — so `docker.Client` gained
`Build` and `RemoveImage`, and the `run` engine can now be asked to build
before it runs. That stays offline: a local base image plus a `COPY`
touches no network.

Two limits, both deliberate and both stated where you meet them.
**Dependencies must be vendored** into `.python_packages`, because the
image ships the host and the Python worker but not `azure-functions` and
real Azure installs `requirements.txt` with a remote build; Nimbus refuses
a deploy without them rather than letting every invocation fail on an
import. And **Python 3.11 is the only runtime**, because each is its own
1.5 GB image; an unknown stack is refused by name.

A function app's logs are in its container console, not in Log Analytics —
real Azure routes them through Application Insights, which Nimbus does not
model. The console carries both the handler's own `print` and the host's
`Executed 'Functions.hello' (Succeeded...)`.

Of everything azurerm insisted on, four are worth repeating:

- **A 501 from the deployment site makes it retry for ever.** Ten minutes
  of "Deployment service came back with a 501 status code, retrying..."
  with the apply never finishing and nothing naming the refused path. A
  404 makes it fail fast. Cloud Storage's `anywhereCaches` lesson one step
  worse: a polite failure that never terminates beats one that merely
  misleads.
- **An empty object is not a safe default.** The generic "unknown action
  returns `{}`" made the provider PANIC with a nil pointer dereference,
  because it dereferences the publishing credentials without checking
  them.
- **`backup` must 404, not answer an empty document.** An empty one reads
  as "this exists and is disabled", and azurerm flattened it into a block
  the configuration never had — a permanent diff.
- **It publishes through `/api/publish?type=zip`**, not the
  `/api/zipdeploy` every tutorial shows, and it checks readiness with
  `GET /deployments` — with no `/api` prefix.

`Hook.SkipSpecDefaults` is new: the generated spec table was inventing
`siteConfig.http20Enabled` as Microsoft's documented `true` where
azurerm's schema defaults it to `false`, and `properties.backup` as an
explicit null. Those defaults exist for the types nobody wrote a hook for,
and for a hand-written type they do harm.

Three bugs of this project's own, all of them old lessons by new roads:
two instances of one engine sharing a role label adopted each other's
containers on a restart; `useDocker` missed the new engine, exactly as
AWS's once missed `s.vms` — so a reflection-based test now counts the
engines and fails if the list is shorter; and a destroy after a restart
left a 3 GB built image behind, because the engine remembers nothing about
having built it once the process has gone.

### Also in this release

Work that landed before the milestone and had not been released yet.

### Functions: a feasibility study that corrects what we believed

Azure and GCP still cannot run a function, but the reason recorded in the
roadmap turned out to be wrong, and wrong in the way that survives: nobody
had tried it. Microsoft DOES publish a Functions host image, and it runs
offline -- a Python function answered through it in a probe.

What is actually hard is that the host expects a deploy, not a mount.
Bind-mounting the code made it find zero functions in both programming
models with nothing in the logs saying why; the identical tree baked in
with a `COPY` loaded and served it. So a Functions deployment needs an
image build -- still offline, since a local base image plus a `COPY`
touches no network, but `internal/engines/docker` has no `Build` verb yet.

The measurements and the resulting design questions are in
`docs/prompts/m20-functions.md`. Nothing was implemented.

### Container Apps: sidecars and replicas that actually run

A template's second container used to be stored and not started, and
`minReplicas` round-tripped as state with nothing acting on it — so an app
with a cache beside it and two replicas asked for applied cleanly, reported
Succeeded, and ran a single container. Worse than an error, because nothing
said so.

Now every container in the template runs, as a group sharing one network
namespace per replica, and `minReplicas` is the number of groups. Requests
are spread across them round robin, and each replica's console reaches the
Log Analytics workspace tagged with its container name.

Measured on a real two-replica app with a redis sidecar: four containers,
the two sidecars in two different namespaces, `nc -z 127.0.0.1 6379`
answering from inside the app container, seven requests split 3/4 across
the replicas, 34 and 32 log lines from each in the workspace, a clean plan,
and a destroy that took all four.

Cloud Run shares the engine, so its sidecars work too. It has no replica
count — nothing here needs one, and the engine side is done if it ever
does.

`maxReplicas` stays inert and `minReplicas: 0` runs one copy: scaling out
means reacting to load and nothing in a local emulator measures load, and
scale-to-zero needs a request to wake a container when the proxy needs
something to forward to. A count above 8 is refused naming the cap rather
than silently clamped. Revisions are still declined, as on Cloud Run.

### Log Analytics: rows that survive a restart, and more KQL

A workspace's rows were memory-only, and losing them did not fail loudly —
a query against a reloaded workspace simply returned nothing, which is
indistinguishable from a workspace nobody has used. They are persisted with
`--persist` now, per workspace, written atomically because the ingestion
goroutine rewrites them every three seconds.

The query subset gained `summarize count()` with an optional `by` column,
`order by`, `sort by`, `top`, `distinct`, `and`/`or` in a `where`, and
`ago()`. That last one is the important one: without it a query's time
range could not be *written*, not merely not honoured, and it appears in
virtually every real KQL query.

The discipline is unchanged — what is not implemented is refused and named,
because a no-op returns every row and an empty result reads as "nothing
logged yet". So parentheses, any aggregation other than `count()`, grouping
or sorting on several columns, and `extend`/`join`/`mv-expand`/`parse` all
still refuse. An aggregation is terminal: after it, only `take` and `limit`
apply, since carrying groups through a pipeline would mean inventing
semantics.

Two details worth knowing: `order by` defaults to **descending**, as KQL
does and no SQL dialect does; and `and` binds tighter than `or`, found by
word boundary so that `contains "android"` is not split in half.

### Condition keys and operators: four to ten, eight to twenty-six

The rule for what belongs in the list is "can the server answer it from the
request in front of it". Nimbus has the request, so it knows the caller's
address, whether the connection is encrypted, what kind of principal it is,
its derived id and the clock — so those are answered now instead of
refused. Tags, organisations and MFA are things it would have to invent, so
they still refuse by name.

The operators gained the Numeric and Date families, `IpAddress`,
`NotIpAddress`, `Null`, the IgnoreCase pair, the `IfExists` suffix, and the
`ArnNotLike` that was simply missing while its three siblings were there.
`ForAllValues:`/`ForAnyValue:` stay unsupported on purpose: they quantify
over a multivalued key, and every key here is a single string.

Two things worth calling out:

- **`aws:SecureTransport` is false, truthfully**, because AWS is served over
  plain HTTP. The standard hardening policy — a `Deny` on
  `aws:SecureTransport: false` — therefore denies everything here. That is
  what the policy says, and a test pins it so nobody smooths it over.
- **The explainer disagreed with the enforcement.** `authz.Explain`
  evaluated with an empty context, so `nimbus can` reported that hardening
  policy as *allowed* while every real request was denied. It takes the
  context now, built from a stand-in request that is honest about what
  Nimbus is, and a test asserts the two paths agree rather than trusting
  that they do.

### A real application, and the three bugs it found

`examples/apps/url-shortener` is the first example here that is an
APPLICATION rather than a tour of one service: a DynamoDB table with a
secondary index, a Lambda doing conditional writes and atomic counters
against it, an S3 bucket it publishes a page to, a log group you read to
see what happened, and the IAM tying them together. It was built to find
out what breaks when services are used together, and it found three
things, none of which any single-service example could have.

- **A versioned bucket could never be destroyed.** `GET /{bucket}?versions`
  fell through to the generic empty document for an unimplemented
  sub-resource, and the aws provider empties a versioned bucket through
  exactly that call — so `force_destroy` deleted nothing, the bucket
  refused to go while it held objects, and the destroy retried past ten
  minutes. `ListObjectVersions` now lists every object as one version with
  id `"null"`, which is all Nimbus keeps.
- **CloudWatch Logs tags were discarded**, under a comment saying they were
  "never read back by anything that matters". The provider reads them on
  every refresh, so a log group with tags applied cleanly and then wanted
  the same change on every plan, for ever.
- **A log group did not survive a restart.** Its existence lived both in the
  store, which persists, and in an in-memory index, which is what
  `DescribeLogGroups` reads — so Terraform said `has been deleted` and
  recreated a resource that was right there.

The second and third are the same lesson as Milestone 18's engine
reattachment and Milestone 11's `Content-MD5`, one service further on; the
first is Cloud Storage's `anywhereCaches` 404 almost exactly.

### Two small things from Milestones 18 and 19

Both about a first contact with the binary that looked like a failure.

- **`nimbus --help` prints usage to stdout and exits 0.** It used to fall
  through to the unknown-command path, which writes usage to stderr and
  exits 2 — rendered in PowerShell as a red `NativeCommandError` block,
  an alarming answer to a command that worked. An unknown command still
  exits 2, where it belongs.
- **Startup says how many files in the data directory it is ignoring.**
  Every store that reads its state off disk skips a file it did not write,
  which is right — refusing to start over a stray file nobody asked about
  would be far worse. But it did that in silence, so an object that was
  genuinely not being served read exactly like one that had never been
  uploaded. `internal/datadir` now prints one counted line per store,
  naming the directory, and nothing at all on a clean start.

  The first version of this counted a pre-`fsname` uppercase directory as
  an orphan. It is not one: `Decode` is a percent-decoder, so a name with
  nothing to decode comes back as itself and a store written before
  Milestone 18 loads exactly as it did. Reporting those would have told
  everyone upgrading that their objects were gone.

## 0.19.0 — 2026-11-17

Milestone 19: surviving a restart. `--persist` promised that state
outlives stopping and starting Nimbus, and nothing in CI had ever checked
it — every Terraform job was apply, verify and destroy inside one process.
That is where four of Milestone 18's six bugs lived.

- **CI restarts Nimbus now.** `restart-control-plane` applies two
  examples, restarts, and requires a **clean plan** — which means every
  field round-tripped through disk exactly as sent, where "the resource
  is still listed" would have passed while all four of those bugs were
  present. `restart-docker` restarts and then **invokes the Lambda**,
  requiring the handler's own output, and fails if a container is left
  behind.
- **Round-trip tests for the two stores that had none**, Cloud Storage
  and DynamoDB. Both assert the wire shape: a 30-digit DynamoDB number
  must survive byte for byte, `{"N":"5"}` and `{"S":"5"}` must stay
  different items, and GCS objects must keep `md5Hash`, `crc32c` and
  `generation`.
- **A function with no running container says so.** It used to answer
  `The function X is still starting. State: Active` — self-contradictory,
  and advice to wait for something that would never happen. Found by
  removing a container with `docker rm` and restarting.
- **Five suspicions disproved and written down**: two restarts behave like
  one, a restart invents no journal runs, a stray file is ignored rather
  than fatal, a container removed externally is correctly not adopted, and
  an apply survives the process being killed mid-flight as long as it
  comes back.
- **A port change is worse than documented on GCP**: an id is the self
  link, so the store accumulates a duplicate of the same resource per port
  used. Kept as a documented divergence; fixing it means rewriting ids on
  load.

## 0.18.2 — 2026-11-17

Milestone 18 closed. Every item on the Windows list has been run, and the
last of them found the sixth bug of the milestone.

- **`local-exec` is `cmd /C` on Windows, where a newline ends the
  command.** `azure-app`'s push provisioner was a two-line heredoc, so
  `docker tag` ran and `docker push` silently did not — the provisioner
  reported success, the apply went green, and the failure surfaced
  minutes later in another system as a pod in `ImagePullBackOff` saying
  `localhost:5001/app:v1: not found`. Joined with `&&` on one line, which
  both interpreters understand, so no per-OS `interpreter` is needed.
- **Every Compute collection has an aggregated form**, not just
  instances. `gcloud compute networks subnets list` — without the
  `--regions` the docs happen to use — answered "Nimbus does not
  implement the Compute collection `aggregated`". Found by running
  gcloud on Windows; not a platform bug.
- **Documentation for people who did not build it**: `INSTALL.md`,
  `CLIENTS.md`, `CLI.md`, `IAM.md`, `TROUBLESHOOTING.md` and
  `ARCHITECTURE.md`, plus a README whose status line had been announcing
  "v0.1.0, Milestone 1" on the front page of a public repository.
- **The rest of the Windows list run**: all four `--enforce-iam`
  examples including Azure RBAC's five-step grant sequence, `az
  deployment` with a real local Bicep compile, `gcp-gke`, `azure-aks`,
  `az aks get-credentials`, the Python storage SDK harness, and
  interactive `nimbus ssh` by hand at a TTY.

## 0.18.1 — 2026-11-12

`--persist` now restores the running things, not just the store.

- **Every engine is reattached on startup.** Only k3s clusters were, so
  after a restart with `--persist` a Lambda read back `Active` and
  answered `ResourceNotReadyException` to every invoke; a container app
  and a Cloud Run service kept their addresses and served nothing; and an
  instance could not be terminated, because the delete never reached a
  container the registry had forgotten. In every case the container was
  plainly `Up` in `docker ps`, which is the least helpful place for the
  evidence to be.
- `funcs` and `run` gained a `Reattach`; `vm` already had one, written,
  unit-tested and called by nobody. The assertion now lives at the cloud,
  where the wiring is, rather than at the engine, where it passed while
  nothing invoked it.
- **`UseDocker` on the AWS server missed the vm engine**, so it kept the
  real Docker client through every test that called it — what the test
  harness's own comment says must never happen.

## 0.18.0 — 2026-11-12

Milestone 18: Windows, actually run. The code had been built and
unit-tested there on every push and never once executed — no Windows
machine had run Terraform, `az` or `kubectl` against Nimbus. Most of the
prompt's suspicions turned out to be wrong, including the one it called
sharpest; the three real bugs were none of them Windows-only.

- **Eight examples apply, plan clean and destroy on Windows**:
  `azure-basic`, `aws-basic`, `gcp-basic`, `azure-storage`,
  `aws-serverless`, `azure-containerapp`, `aws-eks` and `aws-instance`.
  `az` registers through `nimbus az register --run` and drives the blob
  data plane; `kubectl` reaches an EKS cluster through the token
  webhook; `nimbus ssh` works from Git Bash, PowerShell and cmd.exe.
- **An object name is not a filename.** NTFS and APFS are both
  case-insensitive by default, so two keys differing only in case became
  one file — S3 then listed a key that 404'd while the key that worked
  was not listed, and Azure returned the same content under both names.
  `:` opened an NTFS alternate data stream; `?`, `*` and `|` failed the
  write with the error swallowed in both stores. `internal/fsname`
  percent-encodes what a filesystem cannot hold, and is the identity for
  every key in every example here. Only the Linux CI leg was ever immune,
  which is why ten milestones passed without anyone noticing.
- **Every S3 key ending in `.json` was lost on restart, on every
  platform.** `load` skipped all `.json` paths as metadata sidecars,
  including the object's own data file.
- **`--persist` is about shutdown, not about delete.** A destroyed
  Lambda, Container App or Cloud Run service left its container running
  for ever, because two engines checked the keep-running flag themselves
  one level below the only caller that should.
- **A blob name could escape its container.** `../../x` was written two
  levels up, beside the account manifest a blob of that name would
  overwrite. S3 had refused this since Milestone 8; the blob store never
  learned it.
- **`.gitattributes` pins the working tree to LF**, so `gofmt` runs on
  all three CI legs instead of Linux only — it had been skipped there
  with a comment explaining the CRLF problem, which is what stopped
  anyone asking what else CRLF reached. The answer, measured: nothing.
- **A Windows Terraform job joins CI**, applying `azure-basic` and
  `aws-basic`. No Docker: `windows-latest` has no daemon for Linux
  containers, which is a limit of the runner rather than an oversight.

## 0.17.0 — 2026-11-11

Milestone 17: policies attached to the thing, not to the caller.
Milestones 13 and 14 could refuse a request by evaluating what the
CALLER holds. The other half of every cloud's model round-tripped and
decided nothing.

- **An S3 bucket policy decides.** A role whose own policy grants
  nothing but `sts:GetCallerIdentity` now reads an object because the
  bucket says it may, and an explicit `Deny` in a bucket policy beats an
  `Allow` in the caller's own. The `Principal` element was not modelled
  at all — without it a bucket policy grants to everyone — and is
  required in a resource policy and refused in an identity one.
- **An unsigned request is no longer the account root.** It was, which
  meant that with `--enforce-iam` on, sending no credentials was the
  most powerful thing you could do. Anonymous is its own principal now,
  scoped to S3, and `Principal: "*"` is what grants it.
- **A public bucket is badged in the visualizer**, derived by the
  evaluator rather than read off the policy — so a policy granting `*`
  behind `restrict_public_buckets` is correctly NOT public.
- **GCP resource bindings are evaluated**: a Pub/Sub topic's, a Cloud
  Run service's and a GCS bucket's, the last reaching its objects.
  Pub/Sub's `setIamPolicy` was discarding the policy while claiming to
  record it, and Cloud Storage had no bucket IAM endpoint at all.
- **Azure `dataActions` are enforced on Key Vault's data plane.** A
  Contributor can delete a vault and cannot read a secret out of it,
  which is Azure's most surprising true rule. Storage's data plane
  cannot be enforced — Shared Key carries no principal — and the
  roadmap says so.
- **The explanation follows.** `/api/authz` names the bucket policy or
  the binding that decided, answers about objects the store does not
  hold by finding their nearest ancestor, and evaluates a data action on
  the data-plane axis — it would otherwise have told a Contributor it
  may read a secret.
- `internal/authz` was not changed for any of it. Concatenating the
  caller's rules with the resource's IS AWS's same-account rule, a GCP
  resource binding is just another binding, and which Azure axis applies
  rides in the request's context.
- New: `examples/terraform/aws-bucket-policy-enforced`.

## 0.16.0 — 2026-11-11

Milestone 16: one network view, three clouds. It drew a VNet, its
subnets, their security groups and route tables — and it was Azure-only,
declared that way in `render.js`. An EC2 or GCE instance appeared in no
network picture anywhere.

- **The network view serves AWS and GCP**, with the layout and the
  drawing untouched. Only the MODEL became per-cloud: each cloud's table
  exports a `NETWORK` descriptor naming its network and subnet types, how
  a subnet names its network, what hangs off a subnet and how to reach an
  instance's subnet. `networkShape(cloud)` dispatches it the way
  `identityLinks` already did.
- **An instance is drawn inside the subnet it belongs to**, on all three
  clouds — the thing the milestone existed for. Azure goes VM → NIC →
  subnet, AWS reads `subnetId`, GCP reads `networkInterfaces[].subnetwork`.
- **Each cloud's differences are expressed, not flattened.** A GCP
  custom-mode network has no CIDR and its subnets have no chips, because
  a firewall attaches to the network and matches on tags; an AWS subnet's
  route table is found through the route tables' own `associationSet`.
  There is no "public subnet" badge: it means something only on AWS, and
  Nimbus routes nothing.
- **`network.js` is off the Azure exemption list** in
  `test/ui/clouds.test.js`, so a single cloud's type name left in the
  shared drawing fails the build. That guard had never covered GCP at
  all; it does now, verified by injecting a `compute.googleapis.com/`
  type and watching it fail.
- **An export test that passed for the wrong reason, fixed.** It asserted
  a class is styled in the exported SVG by searching the whole of
  `export.js` — which matches a `querySelectorAll` argument. It was green
  while two classes had no rule at all.
- Verified against real applies rather than the fixture: `aws-basic`,
  `gcp-basic` and `aws-instance` each draw, and the instance one shows the
  EC2 instance running inside its subnet.

## 0.15.0 — 2026-11-11

Milestone 15: finishing Azure. It was the only one of the three clouds
that could not run your code, and the only one with nowhere to keep what
anything printed.

- **Azure Container Apps that really run**, on `internal/engines/run` —
  the same engine behind GCP's Cloud Run, unchanged for its second
  caller. An image pulled, a container started, and `curl` against the
  FQDN in the Terraform output returning what it serves. Requests are
  proxied rather than sent to the container's published port, so they
  appear in the activity feed and the FQDN stays stable across restarts.
- **Log Analytics that holds logs and answers queries.** A workspace was a
  shell whose own comment said queries "would find nothing because nothing
  was ever sent to it". A container app's console now lands in the
  workspace its environment names, and `az monitor log-analytics query`
  returns the rows.
- **A KQL pipeline subset** — `where`, `project`, `take`, `limit`,
  `count` — with everything else refused AND named. Both other answers are
  worse: a no-op returns every row, which is the `FilterExpression` trap,
  and an empty result is indistinguishable from "nothing has been logged
  yet". For the same reason an unknown table is empty while an unknown
  workspace is a 404.
- **The app in the visualizer**, linked to its environment, with its log
  lines in the inspector beside it — and in `fixture.json`, so `?fixture`
  shows all of it with no server.
- `examples/terraform/azure-containerapp`, and a Docker-backed CI job that
  applies it, curls the app, waits for its console to reach the workspace,
  queries it, and checks that an unsupported operator is refused by name.

Measured, and three of these changed the work:

- **azurerm polls the RESOURCE for a container app, not an operation** —
  not one `Azure-AsyncOperation` request in a whole debug log. GKE's
  behaviour, the opposite of Cloud Run's. The first run proved nothing,
  because the image was already local; with a real pull it took 27 seconds
  and the container was answering the instant the apply returned.
- **`az monitor log-analytics query` needed no new CLI plumbing**: the
  extension takes its base URL from the metadata document's
  `logAnalyticsResourceId`, which has pointed at Nimbus since Milestone 5
  and gone unused. The command itself is not in az 2.90.0 — it is the
  `log-analytics` extension, which installs only in a shell without
  `REQUESTS_CA_BUNDLE` set.
- **azurerm calls `listSecrets` right after creating an app**, and
  answering it with the generic `{}` put a red "unimplemented action" line
  in the feed for something that was working.

Two bugs came from tests that already existed: the hook invented
`properties.configuration` when a client sent none, and a container app
cannot reach Succeeded against the Docker `Fake` — deliberately, because
`run`'s readiness probe is a real HTTP GET.

## 0.14.0 — 2026-11-11

Milestone 14: Azure RBAC, GCP IAM, and showing why. "Permissions are
recorded but never enforced" is no longer true of any cloud, and Phase 4
is complete.

- **The decision engine needed no change for any of the three policy
  languages**, which was Milestone 13's open question — it had served
  exactly one. The strongest evidence is not that Azure and GCP fitted but
  how: both are pure grants with no Deny, and each has exactly one role
  needing an exclusion rather than an allow-list (Azure's Contributor,
  GCP's `roles/editor`), so both compile a grant to one rule and the
  deny-wins ordering never fires. Two clouds arriving at the same shape
  independently is what says the interface is right.
- **Azure RBAC**, including the scope inheritance that makes it make
  sense: an assignment at a subscription or resource group governs
  everything beneath it. Action names are derived from the ARM type rather
  than tabulated; `notActions` are subtracted, not denied; and matching is
  segment-aligned, because `strings.HasPrefix` would make an assignment at
  `.../rg` silently govern `.../rg-two`.
- **GCP IAM**: project bindings through the curated role catalogue, with
  permissions derived by walking a path's structure. `testIamPermissions`
  now answers truthfully and needs no permission itself, like
  `sts:GetCallerIdentity`.
- **Identity costs no new state on either cloud, because the credential is
  the claim.** Azure derives the token's `oid` from the `client_id` it was
  asked for; GCP takes the `access_token` as the policy member verbatim.
- **The inspector explains a decision** — which of a resource type's
  actions the principal may perform, and which rule decided — from one
  `/api/authz` endpoint backed by each cloud's own evaluator. **`nimbus
  can ACTION RESOURCE`** asks that same endpoint, so the answer cannot
  drift from the behaviour; one table per cloud drives both the request
  path and the CLI and asserts they never disagree.
- **Two examples**: `azure-rbac-enforced`, two root modules where the
  app's second apply succeeds with no change to its own configuration
  because what changed was the permission; and `gcp-iam-enforced`, one
  module, because the google provider makes no startup calls.

Measured, and three of these reshaped the work:

- **azurerm populates a Resource Provider cache when the provider
  configures**, and `resource_provider_registrations = "none"` does not
  skip it — so a principal with no roles fails before reaching the
  resource under test. **And a provider is configured before any resource
  exists**, even with `count = 0` on its only resource, so an Azure
  principal cannot be granted in one apply the access its own provider
  needs to start. That is why that example is two modules.
- **Every Azure example sets `client_id` to the default**, so the derived
  `oid` is not the default object id — and checking only the latter
  refused all of `azure-basic` the moment the flag was on.
- **A path cannot be read by guessing which segments are plural.** A Cloud
  Run service named `s` came out as `run.s.list`.

Verified with all three clouds enforcing in one process, against
`examples/multicloud`: twelve resources, three k3s clusters, clean plan,
clean destroy, no containers left.

## 0.13.0 — 2026-11-10

Milestone 13: authorization that can say no. The project's most-repeated
honest limitation — "recorded, never enforced" — becomes a feature for
AWS, behind an opt-in `--enforce-iam`.

- **A cloud-neutral decision engine** in `internal/authz`: a principal, an
  action, a resource, a context, and the order rules settle in. Explicit
  deny wins, nothing is allowed unless something says so, and a rule that
  *cannot be evaluated* refuses rather than reading as "no". It knows no
  cloud's policy syntax; each cloud compiles its own documents down to a
  `Rule`, which is what Milestone 14 will do for Azure and GCP.
- **AWS IAM evaluation**: real documents, with `Statement`, `Action` and
  `Resource` each a string or a list, `NotAction`/`NotResource`,
  case-insensitive action matching against case-sensitive ARNs, and a
  stated set of condition operators and keys with everything outside it
  refused by name. Six managed policies ship — only those whose real
  document is short enough to transcribe exactly — and any other managed
  ARN refuses and names itself.
- **Identity with no new state**: the SigV4 access key id. `AssumeRole`
  already derives its key from the role's ARN, so a key maps back by
  deriving each role's and comparing; a key that is a role or user *name*
  maps to that entity. Anything unmapped is the account root, which is
  what real root is — no policies, full access — so turning the flag on
  costs nothing: `aws-basic` applies, plans clean and destroys against an
  enforcing server unchanged. `GetCallerIdentity` now reports whoever the
  request resolves to.
- **Refusals that look right**: 403 with each service's own code and
  envelope, the message naming the action, the principal and the statement
  that decided. Every denial reaches the activity feed.
- **`examples/terraform/aws-iam-enforced`**, proving both directions: an
  apply that fails with a legible `AccessDenied`, and the same apply
  succeeding once the policy grants the action. In CI, along with the
  assertion that the flag changes nothing when off.

Measured against aws provider 5.100.0, and the reason the rest of it was
safe to build:

- A denial fails the operation at once and the whole message survives into
  the terraform error. No retry storm.
- **A denied read fails a plan rather than being mistaken for a missing
  object.** The other answer would have made Terraform plan to recreate
  resources that exist, which would be worse than no enforcement. CI pins
  it on `1 to add` specifically.
- A denied HEAD loses its reason entirely — HTTP gives a HEAD reply no
  body, so the provider reports only `Forbidden: Forbidden`. Real S3 is no
  better, which is what makes the feed load-bearing; `X-Nimbus-Denied`
  carries it for anyone reading the response.
- Revoking a permission Terraform needs to *read* its own resources leaves
  a state no plan can escape, because the apply that would restore it
  refreshes first. `-refresh=false` is the way out. Kept as a documented
  trap, since real AWS does the same.

Two bugs found by tests rather than by use: root was being refused for an
unmapped action (whether an action is mapped is a policy question, and
root has none), and buffering the request body once was not enough — the
classifier reads it to EOF, so it has to be put back after the check as
well as before.

## 0.12.0 — 2026-11-10

Milestone 12: the correctness pass. Defects that made Nimbus quietly
**wrong** rather than merely incomplete — the kind that teach a reader
something false.

Four were planned. One of them did not exist, and fixing another uncovered
something worse.

- **S3 multipart upload.** `aws s3 cp` switches protocol by itself above
  8 MB and never attempts a plain PUT, so a large file failed outright.
  Five operations, all hanging off the object's path and told apart by
  query parameters rather than by verb. A multipart object's ETag is the
  digest of the PART digests with a `-N` suffix, not the MD5 of the bytes.
- **...and the ranged GET that found.** The upload worked and the download
  was still wrong: `aws s3 cp` downloads a large object with concurrent
  ranged GETs, and Nimbus advertised `Accept-Ranges: bytes` while ignoring
  the header — so every request returned the whole object and the client
  assembled overlapping copies. A 20,000,000-byte file came back as
  36,777,216 bytes with nothing erroring. `Range` is honoured now: 206 with
  `Content-Range`, 416 for a range past the end, suffix ranges, clamping,
  and the whole object for a header nothing can parse.
- **An AKS cluster's node resource group dies with it.** The `MC_*` group
  survived every destroy, and the cause was structural: a resource group is
  parented to the subscription, so neither of `Store.Delete`'s cascade
  routes could reach it. An audit of every side-effect `store.Put` found no
  others; a Lambda's log group deliberately outlives its function, as in
  real AWS, and is now pinned by a test saying so.
- **The activity feed survives a restart.** It was seeded from the bus's
  in-memory ring, which a new process starts empty, while the timeline
  beside it replayed the journal — two panels, one store, opposite answers.
  It reads `Bus.RecentEvents` now, which excludes the `snapshot` records a
  restart writes: those say something already existed, not that something
  happened.
- **The namespace defect did not exist.** Both the prompt and the roadmap
  said the k3s watcher mirrored only `default`. It never did — it hides the
  system namespaces and mirrors the rest. Proven on all three clouds, and
  the real gap was that nothing tested it: every UI test and the fixture
  used a single namespace, so a false claim stood for three milestones. The
  tests exist now, and the claim is corrected.

## 0.11.0 — 2026-11-10

Milestone 11: compute instances. All three clouds now boot a machine — the
primitive every cloud course opens with, and the one thing Nimbus could not
do despite running Kubernetes, functions and container services.

- **An instance really boots**, on a new cloud-neutral `internal/engines/vm`:
  a container that runs the script it was given, keeps its filesystem across
  a stop and a start, and serves its own metadata. `aws_instance`,
  `google_compute_instance` and `azurerm_linux_virtual_machine` all reach the
  same engine; the plugins supply the image, the script, the keys and the
  metadata, and the engine knows about no cloud.
- **The base image comes from the configuration**, so it really is the
  distribution you asked for. GCE and Azure name theirs semantically —
  `debian-cloud/debian-12` and `Canonical/ubuntu-24_04-lts` give you Debian
  and Ubuntu with `apt` in them — while an AMI id is opaque, so EC2 takes a
  `nimbus:image` tag instead.
- **`nimbus ssh NAME`** gives a shell on an instance on any cloud, without a
  per-cloud table: it asks the running Nimbus which resources record a
  backing container. It is `docker exec`, and says so — Nimbus is stdlib-only
  and cannot run an SSH server, so `ssh -i key.pem` does not work.
- **A metadata service per instance**, reached through the overrides the SDKs
  read (`AWS_EC2_METADATA_SERVICE_ENDPOINT`, `GCE_METADATA_HOST`), because
  169.254.169.254 needs a route only root can add. An SDK inside an instance
  can ask which instance it is; code written against the literal address
  still cannot, and Azure has no such override at all.
- **Azure VMs appear inside their subnet in the network view**, found through
  their NIC — the only view where that relationship is visible, since ARM
  parents a VM to its resource group.
- **CI runs `go test -race` on Linux.** It found three real data races, all
  the same shape and one of them shipped in 0.10.0: a long-running operation
  finished by a background goroutine while a poll serialises it.

### Also in this release: four red CI jobs, fixed

Three causes, none of them visible on a Mac. The two AWS Docker jobs had
never passed since Milestone 8 and the GKE one failed on its first run — all
of it one missing Docker flag.

- **Every container now gets `--add-host host.docker.internal:host-gateway`.**
  That name is a Docker Desktop convenience; on Docker Engine, which is what
  Linux CI runs, it does not resolve at all. A Lambda's `AWS_ENDPOINT_URL`
  and the k3s token-webhook kubeconfig both use it, so EKS and GKE answered
  `kubectl` with a 401 — the API server was up and could not reach the
  webhook to review the token. Passed unconditionally in `docker.runArgs`,
  because a per-cloud opt-in is what was forgotten in the first place.
- **A zip entry and an S3 key are judged as names, not paths.** `funcs.safeJoin`
  deferred to `filepath.IsAbs`, which is false for `/absolute.py` on Windows
  — so an absolute entry was accepted there. `cleanKey` split only on `/`, so
  `a\..\..\x` reached `filepath.Join`, where Windows reads the backslashes
  as separators and the key leaves the data directory. Both now refuse the
  same name on every platform.
- **The Lambda example and its CI job send `--payload fileb://`.** There is no
  inline payload both aws-cli versions accept: v2 reads one as base64, v1
  rejects the flag that fixes that as an unknown option.
- The executable-bit assertion is skipped on Windows, which cannot express one.
- **An AKS test stopped racing the thing it was testing.** It asked for
  credentials straight after the PUT and expected "not ready", which means
  beating the provisioning goroutine: 200 passes in a row locally, and one
  red macOS build. It now holds the cluster un-ready by making the container
  fail to start, which nothing can race.
- **The EKS and GKE jobs wait for the node COUNT before waiting on Ready.**
  `kubectl wait --all` matches only the nodes that exist when it runs, so it
  was returning satisfied with the control plane alone and never waiting for
  the pool's agent to register.

## 0.10.0 — 2026-11-07

Milestone 10: GCP compute. GKE, Pub/Sub and Cloud Run, which finishes the
third cloud — and one apply that stands up a cluster on all three.

- **GKE is real Kubernetes**, on the same k3s engine behind AKS and EKS.
  Clusters and node pools, a node count that really adds and removes agent
  containers, and a token authentication webhook so `kubectl` can reach
  the API server. `nimbus gcp kubeconfig CLUSTER` writes a kubeconfig;
  `nimbus gcp install-auth-plugin` makes `gcloud container clusters
  get-credentials` work too, by shimming the plugin gcloud insists on.
- **Pub/Sub** topics and subscriptions, publish, pull, acknowledge and ack
  deadlines with redelivery — plus **push delivery**, the first thing
  Nimbus does outbound. It POSTs the real envelope, only to endpoints on
  this machine, with bounded retries, and puts every delivery in the
  activity feed.
- **Cloud Run services really run**: any image the Docker daemon can pull,
  started with `PORT` set and every request proxied through, so the
  response is the one the container produced. Revisions, IAM recorded, and
  a URL that is stable across redeploys because it points at Nimbus.
- **`internal/engines/run`** is a new cloud-neutral engine for HTTP
  services, beside `k3s` and `funcs`. A service is not a function: it
  answers any method on any path, it is its own image, and its status code
  is its answer.
- **`examples/terraform/gcp-gke`** and **`examples/terraform/gcp-run-pubsub`**,
  both applying, planning clean and destroying.
- **`examples/multicloud`**: a network and a managed Kubernetes cluster on
  Azure, AWS and GCP in one apply, against one process. Twelve resources,
  three k3s containers, three tabs.
- **The visualizer needed one type-table entry** to draw GKE in the
  Kubernetes view, and one name in a clouds list. No new drawing code,
  which is what Milestones 7 and 8 were for.
- **A `nimbus gcp` command group**: `register`, `kubeconfig`,
  `install-auth-plugin`.
- New protocol facts in CLAUDE.md, including the two that cost the most:
  a GKE node pool's count is computed from the Compute API's instance
  group managers rather than read, and GKE and Cloud Run poll opposite
  things — the cluster's status versus the operation's `done`.
- Two bugs of our own: a count written as an `int` was invisible to a
  reader expecting `float64`, and a node pool's background rescale could
  start a container after the cluster's delete had stopped everything,
  leaving a "successful" destroy with k3s still running.

## 0.9.0 — 2026-11-06

Milestone 9: GCP core. A third cloud, and the one that tested whether
"multi-cloud" survived being built twice.

- **GCP on port 4703**, plain HTTP. `nimbus start --clouds azure,aws,gcp`
  runs all three in one process, sharing the store, the event journal and
  the visualizer.
- **Measured before it was built.** The google provider was pointed at a
  logging server first, and what came back shaped everything: it makes no
  startup calls at all, it never polls an operation that already says DONE,
  and its `*_custom_endpoint` settings carry their API version for some
  services and not others.
- **Resource Manager**: projects over v1 and v3 from one stored project, and
  the project IAM policy — recorded, never enforced.
- **Compute**: networks, subnetworks with secondary ranges, firewalls,
  routes, Cloud Routers, regions and zones, and operations. Routed
  generically on `/projects/{p}/{scope}/{collection}/{name}` with a table of
  per-type fill functions rather than a switch. A PATCH applies only the
  fields its `updateMask` names.
- **IAM**: service accounts, with the email derived from the account id and
  the project so it never drifts between reads.
- **Cloud Storage**: buckets and objects with real bytes on disk, all three
  upload protocols (`media`, `multipart/related` and resumable with its 308s
  and `Content-Range` arithmetic), `md5Hash` and `crc32c` computed from the
  content, delimiter listings, and a bucket that refuses to be deleted while
  it holds anything.
- **The visualizer gains a GCP tab** from a `types-gcp.js` table and one
  line in `types.js` — which was the whole point of the Milestone 7
  refactor. The lint test that forbids a shared module naming a cloud's
  types now covers three clouds, and `gcp` could no longer play the unknown
  cloud in its own assertions.
- **`examples/terraform/gcp-basic`**: a custom VPC, two subnetworks, a
  firewall rule, a service account and a bucket with an object. Applies,
  plans clean and destroys, and runs in CI beside the Azure and AWS examples
  against one server.
- **`docs/GCLOUD.md`**: the endpoint overrides and `auth/disable_credentials`
  that point the `gcloud` CLI at Nimbus.


## 0.8.0 — 2026-11-06

Milestone 8: AWS compute. Three services that run rather than record, and the
k3s engine lifted out of Azure so both clouds share it.

- **The k3s engine is cloud-neutral** (`internal/engines/k3s`). One `Engine`
  per cloud with its own container prefix and registry; Azure keeps its hooks
  and ARM shapes and becomes a caller. The AKS tests and the `azure-aks`
  example passed untouched, which was the point of doing it first.
- **EKS**: clusters and node groups over REST-JSON, backed by real k3s
  containers. `aws eks update-kubeconfig` produces a kubeconfig that works,
  because Nimbus answers the **token authentication webhook** real EKS uses —
  `aws eks get-token` builds its bearer token entirely client-side, so no
  static token can ever match it.
- **Lambda**: handlers that really execute, in `public.ecr.aws/lambda/*`
  images through the Runtime Interface Emulator they ship. Zip or S3 code,
  environment variables, timeouts, `RequestResponse` and `Event` invocations,
  `LogType=Tail`, tags and resource policies. A function reaches Nimbus's own
  services through `AWS_ENDPOINT_URL`, so a handler written for real AWS runs
  here unchanged.
- **DynamoDB**: tables and items, with the expression language the SDKs send —
  `KeyConditionExpression` with BETWEEN and `begins_with`, filters,
  `UpdateExpression` with SET/REMOVE/ADD/DELETE, `if_not_exists`,
  `list_append`, conditions, projections, paging by key, batches. Attribute
  values keep their wire shape end to end, so a 38-digit number survives, and
  an expression Nimbus cannot parse is refused rather than quietly matching
  everything.
- **CloudWatch Logs**: groups, streams and events, with a function's output
  written to `/aws/lambda/<name>` — the emulator's own duplicate START/END/
  REPORT lines filtered out.
- **The Kubernetes view is multi-cloud.** It had one Azure type name in it;
  with that replaced by each cloud's own, an EKS cluster draws with no AWS
  code at all. The AWS inspector gains a summary panel (runtime, invocations,
  item count, cluster endpoint).
- **`examples/terraform/aws-serverless`** and **`examples/terraform/aws-eks`**,
  both applying, planning clean and destroying, both in CI where Docker is.

Fixed along the way: the readiness probe used to be a real invocation, which
ran the handler once at deploy time — a function with side effects performed
them before anybody asked, and the serverless example wrote a phantom item on
every apply. A GET to a path the emulator does not serve answers as soon as
the port is open and runs nothing.


## 0.7.0 — 2026-11-06

Milestone 7: AWS core. A second cloud on the same engine, which is also the
first real test of whether six milestones of "cloud-agnostic" meant anything.

- **AWS on port 4702**, plain HTTP. `nimbus start --clouds azure,aws` runs
  both clouds in one process, sharing the store, the event journal and the
  visualizer.
- **Routed by signature, not by path.** Every Query service posts to exactly
  `/`; STS, EC2 and IAM differ only in the fourth field of the SigV4
  credential scope. Signatures are never verified — a local emulator
  rejecting one could only ever be reporting a clock skew.
- **STS**: `GetCallerIdentity`, `AssumeRole`.
- **EC2 networking**: VPCs, subnets, internet and NAT gateways, route tables
  and routes, security groups and rules, tags, availability zones, account
  attributes, with the describe filters the provider actually sends.
- **S3**, path-style: buckets with the whole sub-configuration matrix, and
  objects with real bytes under `{DataDir}/s3`.
- **IAM**: roles, users, managed and inline policies, attachments, instance
  profiles. Recorded, never enforced, exactly as Azure's RBAC is.
- **`examples/terraform/aws-basic`** applies 14 resources across all four
  services, plans clean and destroys, and CI runs it beside the Azure
  examples against one server.
- **The visualizer is multi-cloud.** Badges, sibling order, the root
  container, the hidden types and any non-containment links all come from
  the cloud's own table; tabs are built from what `--clouds` started; views
  declare which clouds they mean anything for. A test fails the build if a
  shared module names a cloud's types.
- **`core.Store.Update`** fixes a lost update that a real apply could hit:
  two read-modify-writes on one resource used to lose one of the changes.
  It was filed as a flaky AKS test and was not one.

## 0.6.0 — 2026-10-31

Milestone 6: visualizer v2. The visualizer stops being only a live picture
and becomes something you can replay, predict with, and publish from.

- **Replay an apply.** Events are kept in a journal (`events.jsonl`, with
  `--persist`) and grouped into runs; the bar under the canvas steps through
  one, resources appearing in the order the provider created them, with the
  API call behind each step. Replay needs no snapshots: an event already
  names the resource completely, which is what lets a resource that has since
  been destroyed still be drawn.
- **Network view.** VNets as containers with their subnets and address
  ranges, the NSG and route table attached to each subnet, peerings as arcs,
  and a column of network resources attached to nothing — which the tree
  cannot show at all.
- **Kubernetes view.** Namespaces holding deployments, replica sets and pods,
  nested by ownerReferences rather than by name, with each service joined to
  the pods its selector matches, pod phase and restarts. The watcher now
  mirrors replica sets, service selectors and restart counts.
- **Plan view.** `nimbus plan-view plan.out` draws a `terraform plan` on the
  graph before it is applied: `+`, `~`, `-` and `-/+` in Terraform's own
  notation, with a ghost card for each resource that does not exist yet.
- **Export.** Any view as a standalone SVG or a 2× PNG, light-themed.
- **ES modules.** `app.js` is now eleven modules with no build step and no
  CDN, and the pure ones have unit tests run by `node --test 'test/ui/*.test.js'` — the
  visualizer's first. A Go test walks the import graph so a typo in a module
  path fails the build rather than the browser.
- **`?fixture`** renders a sample stack with no server state, which is how the
  browser, theme and phone-width checks are done.
- Phone width: the header wraps instead of pushing the resource counts and
  Reset off the right-hand edge.

Found by running the whole thing against a real `azure-app` apply, and
fixed before the milestone closed:

- A replay opened on its **last** step, which is pixel-identical to the live
  graph, so picking a run appeared to do nothing. It starts at the first step
  and plays.
- A replay began from an **empty world**, so it ended holding only what that
  run had touched — the subscription was missing at 24/24 although it was
  there live. Each run now carries what existed when it began. That needed a
  snapshot written to the journal at startup, because the journal only ever
  hears about changes and a restart is not one.
- An empty view drew a blank canvas. `examples/terraform/azure-app` has no
  virtual networks at all, so the network view was correct and looked broken;
  each view now says what it would draw.
- `node --test` is given a glob, not a directory: node 24 tries to load a
  directory argument as a module, so CI failed where the same command passed
  locally on node 26.

## 0.5.0 — 2026-10-31

Milestone 5: breadth. Most Azure types now have the right shape without
anyone hand-writing a hook, and ARM/Bicep templates deploy.

- **Spec-driven types.** `tools/specgen` (its own module; the main module
  stays stdlib-only) reads Microsoft's published OpenAPI specs and emits the
  table of fields the server owns — 53 types, 444 fields, from the AZ-104/305
  scope. `put()` applies it to any type with no hook, so a NAT gateway comes
  back with `etag`, `resourceGuid`, `provisioningState` and an empty `subnets`
  array that nobody wrote code for. The specs are fetched and cached; only the
  generated table is committed.
- **Three rules the table obeys**, each tested: never overwrite what the
  client sent, never invent a nested object the client did not ask for, and
  derive every generated value from the resource ID so two identical writes
  read back identically.
- **Template deployments.** `Microsoft.Resources/deployments` expands a
  template and creates each resource by PUTting it back through the same
  server, so hooks run and the visualizer draws each one appearing. Includes
  the expression language Bicep emits, resource *and* property copy loops,
  dependency ordering from `dependsOn` and from any `resourceId()` in a body,
  outputs with `reference()`, `validate`, `what-if` and deployment operations.
- **`examples/bicep`** deploys a VNet, its subnets, an NSG and a storage
  account through the real `az` CLI, and redeploying it changes nothing.
- **A third tier in the visualizer.** Resources are now "accepted (state
  only)", "modelled from the API spec" or "backed by a local engine", and the
  header counts how many are still accepted-only.
- Etags are derived from the resource ID rather than regenerated per write,
  which is what made a redeploy a true no-op.
- Three things running the real `az` CLI found, each fixed with a test: it
  sends a deployment body that is not JSON (the template is spliced in under
  an unquoted key); parameter defaults are expressions and have to be
  evaluated; and a freshly started Nimbus listed no subscription, so `az
  login` fell back to using the tenant id as the subscription id.

## 0.4.1 — 2026-10-31

Fixes found while proving `az keyvault` against Nimbus on macOS, which is now
the last of Milestone 4's done-criteria to be verified with a real client.

- `nimbus az register` trusts the CA before it calls `az`, not after. The very
  first command, `az cloud register`, fetches `/metadata/endpoints` over TLS,
  so the old order failed with an SSL error blaming the network. `--run` now
  sets `REQUESTS_CA_BUNDLE` on each child process, so it works whatever the
  shell has exported.
- It also turns off MSAL's instance discovery
  (`core.instance_discovery=false`), which otherwise validates our authority
  by calling the real `login.microsoftonline.com` — reaching the internet and
  then failing, since the CA bundle no longer trusts public certificates.
- Re-registering an existing cloud falls back to `az cloud update` instead of
  exiting, so running the command again after a port change works.

## 0.4.0 — 2026-10-31

Milestone 4: identity, secrets and a container registry. An app on the
emulated cluster now pulls its image from an emulated ACR and reads its
password out of an emulated Key Vault.

- **Key Vault**, both planes. The vault resource carries a `vaultUri` on
  `{vault}.vault.nimbus.localhost:<port>`, and that host serves secrets for
  real: set (every set makes a version), get by version, list, versions,
  attribute updates, delete, and the recycle bin — recover and purge. The
  vault itself soft-deletes too, so azurerm's destroy-and-purge and its
  recover-on-collision both work.
- **Managed identities and RBAC.** User-assigned identities with stable IDs,
  any resource's `identity` block completed generically, role assignments
  stored as extension resources at any scope, and Azure's built-in role
  definitions served with their real GUIDs so `role_definition_name` lookups
  resolve. Nothing is enforced: Nimbus records permissions, it does not check
  them.
- **ACR** backed by a `registry:2` container per registry, with
  `loginServer = localhost:<port>` so `docker push` works with no daemon
  configuration at all. Each k3s node gets a containerd mirror pointing that
  host at the registry container, written to `certs.d`, which k3s honours
  without a restart — so a registry created after a cluster is still pullable.
- **Log Analytics** as an honest stub: stable `customerId` and shared keys,
  nothing that ingests a log.
- **`examples/terraform/azure-app`** applies, plans clean and destroys: a
  registry, a vault with a secret, an identity, two role assignments, a
  cluster, and a `kubernetes_deployment` whose pod pulls the pushed image and
  reads the secret from its environment.
- **`nimbus az register`** teaches the `az` CLI about Nimbus as a custom
  cloud, which is what `az keyvault` needs — az never reads our metadata
  document.
- **Visualizer**: a vault's secrets are listed by name with a per-secret
  reveal button, and role assignments are drawn as dashed links from the
  identity that owns the principal to the scope they cover.

Five things the real provider found, each now a regression test: the Key
Vault challenge's authority must carry a tenant path or go-autorest panics
on it; an ARM read of a vault triggers a data-plane read of certificate
contacts, where 501 crashes the provider and 404 is correct; identity
deletes must be synchronous; a vault URI is mapped back to a resource ID
through `/subscriptions/{id}/resources`; and purging a vault is
long-running. Plus one of our own: a registry container outliving Nimbus
held the port its login server names.

## 0.3.0 — 2026-10-30

Milestone 3: AKS. `azurerm_kubernetes_cluster` starts a real Kubernetes
cluster — k3s in Docker — and `kubectl` talks to its actual API.

- **`internal/engines/docker`**: the `docker` CLI driven through
  `exec.Command`, with a `Fake` so the whole AKS hook is testable without a
  daemon. Daemon-down is recognised across runtimes and never mistaken for an
  operational failure; every call is timeout-bounded, because a hang tells you
  nothing while an error names Docker.
- **Real async operations.** The operation endpoint tracks per-operation
  state instead of always answering `Succeeded`, and `Hook` gained
  `Provision`/`Deprovision`, which run in the background while the write is
  answered immediately with `provisioningState: Creating`.
- **`examples/terraform/azure-aks`** applies, plans clean, scales
  `node_count` by adding agent containers, plans clean again, and destroys
  every container.
- **Credentials** are built from k3s's PEM files read out of the container,
  not from `k3s.yaml` — generating a kubeconfig is string formatting, parsing
  YAML is the one thing the stdlib cannot do. The same certificates give
  Nimbus an HTTPS client for the cluster API, so no `client-go` either.
- **The visualizer shows what is inside the cluster**: nodes, deployments,
  pods and services polled every few seconds and mirrored into the resource
  store, so the browser needs no Kubernetes knowledge.
- With `--persist`, clusters survive a restart and Nimbus reattaches to them,
  rebuilding the identical kubeconfig from the same container's certificates.

Bugs found by running the real provider: `kubeletidentity.resourceId` must be
a full ARM ID, not a name; and azurerm scales a node pool by writing the
`agentPools` child and reading the count back off the parent, so the two must
be mirrored.

## 0.2.0 — 2026-10-30

Milestone 2: the storage data plane. Storage accounts and containers are the
first resources Nimbus genuinely backs rather than just remembering.

- **Blob, Queue and Table services**, stdlib-only, speaking the XML and OData
  wire formats the real clients expect. Containers, blobs (including Put Block
  / Put Block List for large uploads, byte ranges and metadata), queues with
  real visibility-timeout semantics, and tables with an OData `eq`/`and`
  filter subset.
- **Shared Key authentication is verified**, not waved through: a wrong key
  fails exactly as it would against Azure. Test vectors are signed by
  Microsoft's own SDKs rather than a second reading of the documentation.
- **`examples/terraform/azure-storage`** applies, plans clean and destroys.
- **`az storage blob upload/download/list`** works against a connection string
  from `nimbus env azure --storage-account NAME`.
- **`test/storage-sdk`** drives all three services with the Azure SDKs for
  Python, including a 2 MB block upload compared byte for byte.
- **Data survives `--persist`**: each account gets a directory under
  `~/.nimbus/data/storage`, with blobs as plain files you can `cat`.
- **Visualizer**: containers appear under their account, the inspector lists
  blobs with sizes and download links, and the four ARM `*/Services/default`
  plumbing resources are hidden from the graph.

Addressing, which was the milestone's real design problem: azurerm builds
data-plane URLs from the metadata suffix, not from `primaryEndpoints`, so a
bare hostname would send it to port 443 — which needs root. The suffix now
carries our port. Nested `*.localhost` names resolve to loopback on both macOS
and Windows with nothing installed, so no DNS tooling was needed.

Bugs found by running real clients, each with a regression test: the Table
service signs differently from blob and queue; storage accounts need four ARM
child resources or azurerm polls forever; containers created through ARM must
exist in the data plane; `Content-MD5` is a content setting and computing one
causes a perpetual blob replacement; metadata names must come back lower-cased
and un-canonicalised.

## 0.1.1 — 2026-10-30

First run against the real Terraform azurerm provider (4.81.0), on macOS 27
arm64. `examples/terraform/azure-basic` applies, plans clean and destroys;
state survives a `--persist` restart between apply and destroy; every resource
imports into a fresh state with a clean plan.

- **Fixed:** macOS rejected the server certificate Nimbus generates
  (`x509: "localhost" certificate is not standards compliant`). Apple caps the
  validity *span*, and backdating `NotBefore` put ours one hour over. Now 397
  days, computed from `NotBefore` as a UTC duration.
- **Fixed:** `EnsureCerts` reissued the CA whenever it reissued the server
  certificate, which would have forced a keychain re-trust. It now reuses an
  existing CA and reissues only the leaf, including when the leaf is near
  expiry or has a span macOS would reject.
- **Fixed:** a resource's `id` and `name` were taken from the request path on
  every write, so a client addressing an existing resource with different
  casing renamed it — a perpetual Terraform diff waiting to happen.
- Added tests for PATCH on a missing resource, malformed PUT bodies, cascade
  delete ordering, case-insensitive IDs across every verb, and the visualizer
  API, which had none.
- Added CI: `go vet` / `go test` / build on Linux, macOS and Windows, plus
  Linux jobs for the SDK harness and a real Terraform apply → plan → destroy.
- Investigated and did not change: azurerm's 20 s resource-group create and
  10 s-per-delete are client-side constants that nothing we return affects.

## 0.1.0 — 2026-10-30

- Azure Resource Manager emulator: metadata, client-secret tokens, OpenID discovery, generic CRUD for any resource type, resource groups, virtual networks and subnets with VNet/subnet sync, fast async-operation polling.
- Core store with cascade delete, optional persistence, event bus.
- Visualizer: live topology graph, activity feed, inspector; embedded, offline.
- Verified with `hashicorp/go-azure-sdk` via `test/sdkcompat`.
