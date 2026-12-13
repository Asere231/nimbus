# Handoff — S3 no longer loses data

Written 2026-12-13, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, what remains and the
instruction for the next job are all here.

## What the job was

Nimbus emulates Azure, AWS and GCP on one machine. The permissions audit of
2026-12-12 had found two S3 calls that answered success and destroyed data:
`aws s3api copy-object` wrote an empty object, and `put-object-tagging`
replaced the object's content with the tag XML. The job was to measure the
whole family of that fault, show Bryan the plan, and fix it.

Fifteen findings were measured with aws-cli 1.40.33 and the Terraform aws
provider 5.100.0. Bryan approved fixing all fifteen and recording the bucket
settings that are forgotten.

| | Commit |
|---|---|
| The fixes, their tests, the checked permissions, the CI step | `9a52b63` |
| Docs | `e194de2` |
| The enforced example may read its object's tags | `42b53da` |

## The cause

An object had four operations, PUT, GET, HEAD and DELETE, chosen by the HTTP
method. S3 puts the rest of what a request says in the query string and the
headers, and Nimbus ignored whatever it did not know there. What was left of
the request was an ordinary upload or an ordinary delete.

There is now one table of operations, in `internal/aws/s3_request.go`. The
handler and the permission check both read it, so a request cannot be judged
as one thing and served as another. A write that the table does not know is
refused by name and changes nothing.

## What was found, and what it does now

| # | Before | Now |
|---|---|---|
| 1 | Every copy wrote 0 bytes and answered success | CopyObject copies the bytes, the metadata and the tags. `REPLACE` takes the request's own. The ACL, storage class, encryption and website redirect are never copied |
| 2 | Copying an object onto itself emptied it | Refused with 400 `InvalidRequest` when nothing would change. Changing metadata that way works, and so does restoring an old version |
| 3 | `aws s3 mv` deleted the source and left 0 bytes | The move works |
| 4 | A copy from a missing source answered success | 404: `NoSuchKey`, `NoSuchBucket` or `NoSuchVersion` |
| 5 | `upload-part-copy` stored an empty part; `aws s3 cp` of a large object between two S3 paths failed | Works, with a byte range |
| 6 | `put-object-tagging`, `put-object-acl`, legal hold, retention and any unknown `PUT key?x` replaced the content | Tags, ACL and attributes are served for each version. Everything else is refused by name |
| 7 | `delete-object-tagging` and any unknown `DELETE key?x` deleted the object | The same |
| 8 | An unknown `DELETE bucket?x` deleted an empty bucket, and `PUT new?x` made one | Refused by name |
| 9 | `If-Match` and `If-None-Match` were ignored on uploads and deletes | Honoured on uploads, copies, completed multipart uploads, deletes, and per object in a batch delete. 412 when they fail. The check and the write are one step under one lock |
| 10 | A 270 MiB upload was stored as its first 256 MiB | 400 `EntityTooLarge` |
| 11 | A completed multipart upload used every part sent | It uses the parts the client lists. A wrong one is `InvalidPart`, a wrong order `InvalidPartOrder` |
| 12 | A wrong `Content-MD5` was stored | 400 `BadDigest`. `--write-offset-bytes`, which replaced the object, is refused |
| 13 | With `--persist`, of the keys `a` and `a/b` one was gone after a restart | Both survive. So does a key too long for a file name |
| 14 | A lifecycle filter of a prefix and a tag, or a prefix and a size, was accepted, and would have deleted everything under the prefix | Refused by name, as a tag alone already was |
| 15 | Tags, `Cache-Control`, `Content-Encoding`, `Content-Disposition`, `Content-Language`, `Expires`, storage class, website redirect and encryption headers were dropped, and Terraform planned them back | Kept and sent back. The storage class and the encryption change nothing real |

**Three more were found while building**, and fixed because they are the same
fault:

- Writing the key `app` deleted, on disk, the older versions and the metadata
  of a key called `app.v1`. The pattern that finds the old versions of one key
  matched the files of the other. A test of number 13 found it.
- `DELETE key?versionId=` with nothing after it deleted the current version,
  which is what a script with an empty variable sends. It is refused.
- `abort-multipart-upload` with an empty upload id was an ordinary delete of
  the object. It answers `NoSuchUpload`.

These last two were read in the code and are covered by tests. They were not
run live against the old version.

## Permissions

With `--enforce-iam`, from AWS's pages, read 2026-12-13:

- A copy needs `s3:PutObject` on the destination and `s3:GetObject` on the
  source, or `s3:GetObjectVersion` when it names a version. The source is
  decided before anything says whether it exists.
- Tags and ACLs have their own permissions, and another for an older version.
  An upload or a copy that carries `x-amz-tagging` also needs
  `s3:PutObjectTagging`, and one that carries `x-amz-acl` needs
  `s3:PutObjectAcl`.
- `If-Match` with an ETag also needs `s3:GetObject`.

Twenty-four rows were added to `internal/aws/testdata/iam_checked.json`, which
has 316 requests now. A row can carry headers, and the second permissions a
request needs. A test fails when an object operation is served with no row.

## Where Nimbus differs, and what is not known

- Legal hold, retention, restore, select, torrent, rename, annotations and
  changing an object's encryption are refused with 400 `NotImplemented`. AWS's
  own status for that code is 501. The SDKs retry a 5xx five times, so Nimbus
  answers 400.
- An ACL is stored and never evaluated, as for buckets. One that grants
  something no canned ACL grants is refused, and not stored as the nearest.
- A batch delete with an ETag for an object is authorized without
  `s3:GetObject`, because S3's bodies are not read for the permission check.
- What AWS answers to a copy onto itself that changes nothing is from memory.
  No page of AWS's was found that gives it.
- Terraform's `aws_s3_object_copy` sends no directive, so the source's tags are
  copied, as AWS documents. A copy of a tagged source that declares no `tags`
  is therefore a plan that is never empty. Declaring the tags, or
  `tagging_directive = "REPLACE"`, empties it.

## How it was proven

**Tests.** `internal/aws/s3_dataloss_test.go` has 22. Run against the code as it
was before the job, 21 failed, and the one that passed is the control: it
checks that a presigned upload still works.

**Teeth.** Forty-seven breaks were made one at a time on a small copy of the
tree, each confirmed to be in the file before the run, with `-count=1`.
Forty-six were caught. The other was a check of the declared length that
did nothing a later check did not do, so it was removed.

**Live, aws-cli 1.40.33**, on scratch servers:

| What was run | Result |
|---|---|
| Copy in a bucket, across buckets, onto itself with and without a change, from a missing key | 11 bytes; 11 bytes; changed and refused; `NoSuchKey` |
| `aws s3 cp`, `mv` and `sync` between S3 paths | every object 11 bytes, the moved source gone |
| `aws s3 cp` of a 20 MiB object between S3 paths | 20,971,520 bytes |
| A copy of an older version onto its key | the old content is current, three versions listed |
| Set, read and delete tags; set and read an ACL; read attributes | the object is unchanged after each |
| Legal hold, retention, restore, torrent, select, and five unknown parameters | refused, the object unchanged |
| `--if-none-match '*'`, `--if-match` with a wrong ETag, on put and delete | 412, the object unchanged |
| A 270 MiB upload; a wrong MD5; an append | refused, nothing stored |
| A multipart upload of two parts completed with one | that one part |
| Unknown DELETE and PUT on a bucket, and `delete-bucket-metadata-table-configuration` | refused, the bucket still there, none made |
| Lifecycle filters of prefix and tag, prefix and size | refused |
| `--persist` and a restart, with `a`, `a/b`, `dir/`, `dir/x`, `p//q`, `.`, `./z`, `x/.`, `app`, `app.v1`, and tags as the last write | all there, with the tags |
| A data directory written by the old version | loads |
| `--enforce-iam`: a role that may only write copies; one that may also read one bucket | refused; that bucket only, and the same refusal for a source that does not exist |
| A role that may only tag | tags and reads tags; its upload is refused |
| Controls: put, get, delete, presign, 20 MiB up and down, bucket tags and ACL, `rb --force` | unchanged |

**Terraform 1.16.4, aws provider 5.100.0:** a bucket, an object with
`cache_control`, `tags` and `metadata`, and two `aws_s3_object_copy`. Four
created, the next plan said "No changes", four destroyed.

**Not run live:** `If-Match` on a copy and on completing a multipart upload, the
source's own conditions, part ranges beyond the ones the CLI sends, an ETag in
a batch delete, and keys too long for a file name. The tests cover them.

**Checks.** `gofmt`, `go vet ./...`, `go test ./...`, the 123 visualizer tests,
and `internal/aws` and `internal/core` under `-race`. Windows by CI only.

**CI.** The first run, 49156278712 on `e194de2`, had one red of 30, and it was
real. The `*-enforced` job runs `examples/terraform/aws-iam-enforced`, whose
role manages an `aws_s3_object` and had no `s3:GetObjectTagging`. Terraform
reads the tags of every such object. Nimbus used to answer that call with the
object itself, and to ask for `s3:GetObject`; it now asks for what AWS asks
for. The example's policy was wrong for AWS too, and has the permission now.
The job's three AWS steps were then run locally from the workflow's own text,
and passed. Run 49157643476 on `42b53da` passed 30 of 30. The new step, "S3
copies, moves and tags keep the bytes", passed in both, with aws-cli v2.

## What remains

Recorded in the Intake section of `docs/ROADMAP.md`, under S3, and not fixed:

- **Some settings of a bucket are accepted and forgotten.** A PUT of CORS,
  website, logging, notification, object lock, accelerate, request payment,
  replication or metrics answers 200, and reading it back says nothing is set.
  No object is lost by it.
- A part under 5 MB that is not the last is accepted, where AWS refuses the
  upload.

Cloud Storage's `rewriteTo` and `copyTo` are refused with 400 and store nothing,
measured on 2026-12-13. **Azure's blob store was not checked** for this family
of faults.

The next job is **certificate backup**: Key Vault backs up keys and secrets and
not certificates, and it needs its own design. After it, **expired
credentials**. `docs/SHORTCOMINGS.md` comes last of all, and is Bryan's to ask
for. `docs/ROADMAP.md` counts 117 Shipped, 32 Known limits and 1 Intake. Build
from Intake only when Bryan asks.

Do not redo this job, the permissions audit
([HANDOFF-PROMPT-IAM-AUDIT.md](HANDOFF-PROMPT-IAM-AUDIT.md)), nor anything in
the "Do not redo finished items" list of
[HANDOFF-PROMPT-ARM-IDS.md](HANDOFF-PROMPT-ARM-IDS.md).

## Disk

| | Free |
|---|---|
| Before | 10 GiB |
| After | 12 GiB |

The Go, uv and npm caches were emptied at the end. Docker's images are the same
11.6 GB and its build cache the same 8.5 GB as before. This job started no
container, and none is left, nor any volume. Nothing was downloaded but
documentation.

## The same instruction, for the next job

Bryan pastes a job prompt. No usage guard: work until the job is done and push
only at the end. Fetch first, pull `--ff-only` only if behind; never merge,
never force, never over a dirty tree. Measure before editing, show the plan and
wait for approval. Ask before any download other than documentation. Check the
disk before starting (`df -h /System/Volumes/Data`, `docker system df`); if it
is short, `docker system prune -f` and `docker volume prune -f`, both without
`-a`, and the Go, uv and npm caches and `~/Library/Caches` may go without
asking, and nothing else. The Trash is Bryan's to empty. Still short: stop and
say what is big.

Test first, and break each fix on a small copy of the tree (`internal`, `cmd`,
`go.mod`, `docs`, `README.md`), with the break confirmed and `-count=1`. Prove
it live with the real client, controls included. A new request, role or managed
policy needs a row in its cloud's checked table, read from the provider's page
and not from what Nimbus answers. Remove containers with `-v`, and run
`docker volume prune -f` after the session. Stop only what you started. Run
`go test ./internal/core/` before committing docs, because it guards the counts
at the head of "Later" in the roadmap.

One commit per change, pushed to `main` at the very end. Then read CI on the run
whose `headSha` is the pushed commit, docs-only commits included, with
`gh api repos/Asere231/nimbus/actions/runs/<id>/jobs`. The reds that are not
failures are in "Reading CI" in `docs/ROADMAP.md`. Write only what was measured,
and never claim a step that was not run.

Messages to Bryan are as short as possible, like a caveman's. The handoff is
not: full sentences, complete, self-contained, with this same instruction and no
secrets, committed, pushed, and printed in full.
