# Changelog

All notable changes to this project are documented here. The format is
based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

The versioning contract is the MCP tool surface: tool names, input and
output schemas, resources, and documented behavior. Package layout, log
lines and error wording outside the `[class]` prefix are not part of it.

Sections appear in this order: Added, Changed, Deprecated, Removed,
Fixed, Security. One line per change. A change that needs the reader to
act starts with **Breaking:**. The section for a tag is its release note,
lifted verbatim.

## [Unreleased]

### Added

- `upload_file` also uploads an MP4 or WebM video of at most 100 MiB, which GitLab plays in a comment or description.

## [4.5.0] - 2026-12-03

### Added

- `get_group` reads a group's visibility, who may create projects in it, and the branch name and protection it gives new projects.
- `list_protected_branches` lists a project's protected-branch rules: who may push, merge and unprotect, force push, and whether a group sets the rule.
- `update_protected_branch`, a Ship tool, sets who may push to and merge into a protected branch: no one or maintainers. The branch stays protected.
- `create_project`, a Ship tool, creates an empty private or internal project in a group that `GITLAB_MCP_WRITE_NAMESPACES` lists. It registers only when that setting is set.

## [4.4.0] - 2026-11-18

### Added

- `search_epics`, `get_epic` and `list_iterations` read Premium epics and iterations, in the `planning` toolset.

### Changed

- `apply_suggestions` refuses a suggestion that replaces more than one line unless `from_line` and `to_line` name them, so a client's prompt shows the lines removed.
- A write GitLab refuses with 401 while the token still works answers `[forbidden]`, not `[auth]`, after one read of the account.

### Fixed

- `search_issues` no longer suggests `scope: all` across the instance, which gitlab.com refuses; it says to pass a group or project.

### Security

- The login's loopback server, which `govulncheck` found reachable, could crash on a header race in `net/http`; built with Go 1.27.4, which fixes GO-2026-6859 (CVE-2026-97054).

## [4.3.0] - 2026-11-04

### Added

- `get_project` reports `merge_pipelines_enabled`, `merge_trains_enabled` and `merge_trains_skip_train_allowed`, null on plans without them.
- `merge_merge_request` results carry `merge_train`: `joined`, or `skipped` when GitLab merged at once outside the train.

### Changed

- `merge_merge_request` refuses `[blocked]` on a project with a merge train unless `auto_merge` is set, which adds the merge request to the train.
- `cancel_auto_merge` uses the route GitLab 19.5 added, since 19.5 deprecates the old one.

## [4.2.1] - 2026-11-04

### Changed

- `gitlab-mcp --dump-schemas` also prints the instructions the server gives a client, for the full surface and for the default, read-only and `read_api` configurations.
- For contributors: `make check` runs a docs gate. Decisions carry IDs in `docs/architecture.md`, and every citation must resolve.
- For contributors: what was verified about GitLab lives in the comment at the code that depends on it, naming the live step that checks it.
- For contributors: a GitLab or GraphQL client library cannot be imported; the lint fails on it.
- For contributors: live-driver steps and spikes carry names. `-spike` is `-only-spike`, which takes a key such as `merge-status`, not a name; `-help` lists the keys.

## [4.2.0] - 2026-11-01

### Changed

- Every write that changes or removes something, starts a pipeline or links items now says `destructiveHint: true`, as the MCP spec reads `false` as "only additive updates": edits, comments, reviews, commits, reactions, links, new branches, tags and merge requests among them, 29 tools in all. Only the 6 writes that add something and start nothing say false: `create_issue`, `create_label`, `create_milestone`, `create_snippet`, `add_todo` and `upload_file`. claude.ai, Claude Desktop and Codex may now ask before the 29; if you run them unattended there, allow them again. None moves behind a flag or needs `confirm`.

## [4.1.4] - 2026-10-28

### Changed

- `get_merge_request` says when GitLab has not finished checking whether a merge request can merge, such as right after a push, and to read it again in a few seconds; each read asks GitLab to check.

## [4.1.3] - 2026-10-24

### Fixed

- The Claude Desktop bundle's profile field says what a profile name may be, and the refusal of any other name says the same.
- A setting of spaces alone is unset, as an empty one is, and the spaces around a value are dropped: `GITLAB_MCP_LOG_LEVEL`, `GITLAB_MCP_LOG_FORMAT` or `GITLAB_MCP_HTTP_TIMEOUT` set to a space no longer stops the server, and `logout` no longer warns about a `GITLAB_MCP_REFRESH_TOKEN` of spaces.

## [4.1.2] - 2026-10-24

### Changed

- The Claude Desktop bundle's profile field defaults to empty, which means the default profile as it did before.

### Fixed

- The Claude Desktop bundle's Ship field names every tool it registers: applying review suggestions and moving an issue to another project were left out.

## [4.1.1] - 2026-10-24

### Fixed

- The Claude Desktop bundle says that Read-only cannot be combined with the Ship or Destructive switch. The server refuses that combination at startup, and the bundle offered all three without saying so.

## [4.1.0] - 2026-10-24

### Added

- The Claude Desktop bundle asks for the Ship and Destructive switches, the toolsets and the write namespaces, each off or empty unless you set it, names GitLab's privacy policy, and carries the README beside `LICENSE` and `NOTICE`.

## [4.0.1] - 2026-10-23

### Fixed

- `search` with `scope: blobs` or `wiki_blobs` no longer fails when the term matches a file's name; GitLab sends that row's blob id as a string, which the server tried to read as a number.

## [4.0.0] - 2026-10-23

### Added

- `rerequest_review` asks a reviewer of a merge request for a new review, as after addressing the changes they requested: GitLab sets their review state back to unreviewed and notifies them. It takes the review state you read as a witness, refuses a reviewer who approved, since GitLab would remove that approval, and refuses one who has not reviewed since being asked. GitLab has no REST route for it, so this is the server's first GraphQL call, a single fixed mutation.
- `make_issue_public` makes a confidential issue public. It registers only with `GITLAB_MCP_ENABLE_DESTRUCTIVE=true`, needs `confirm: true` and the `updated_at` you read, and Claude Code asks on every call.

### Changed

- **Breaking:** the Go module path is now `github.com/mmedum/gitlab-mcp/v4`, as Go requires for a new major version; install with `go install github.com/mmedum/gitlab-mcp/v4/cmd/gitlab-mcp@latest`.
- **Breaking:** `update_issue` no longer makes a confidential issue public, whatever the flags; `confidential: false` on one is refused `[blocked]`. Use `make_issue_public`, which needs `GITLAB_MCP_ENABLE_DESTRUCTIVE=true` where this needed `GITLAB_MCP_ENABLE_SHIP=true`. Your client's approval of `update_issue` no longer covers publishing an issue.
- **Breaking:** `delete_label` and `delete_milestone` carry Claude Code's `requiresUserInteraction` mark, since each takes what it deletes off every issue and merge request for good. Claude Code now asks on every such call whatever your allow rules say, and refuses it in a run that cannot ask (`-p`, dontAsk). Other clients are unchanged.

### Fixed

- `update_issue` no longer sends `confidential: false` for an issue its read shows public, so it cannot undo someone making the issue confidential in the meantime.

## [3.0.0] - 2026-10-22

### Added

- `link_merge_requests` and `unlink_merge_requests` make one merge request wait for another to merge, in one project or two, and remove that dependency. `get_merge_request` shows both sides as `blocked_by` and `blocks`. GitLab holds the merge only on Premium.

### Changed

- **Breaking:** The server no longer asks you before a write. Your MCP client approves each call: Ship and Destructive tools are marked destructive, which claude.ai, Codex and VS Code prompt for, and in Claude Code an `ask` rule per tool does it, as the README shows. Registration, `confirm: true`, the guards and the witnesses are unchanged. A client that runs with nobody watching can now make every write its flags register, so leave `GITLAB_MCP_ENABLE_SHIP` and `GITLAB_MCP_ENABLE_DESTRUCTIVE` off for one.
- **Breaking:** `apply_suggestions` takes `suggestions`, each an `id` with the `text` that `list_discussions` shows for it, in place of `ids`. A text that differs from GitLab's, indentation included, is refused `[stale]`, so what is committed is what was read, and your client's prompt shows it. A suggestion longer than `list_discussions` shows is refused.
- No tool carries Claude Code's `requiresUserInteraction` mark, so your own allow and ask rules decide each call.
- **Breaking:** the Go module path is now `github.com/mmedum/gitlab-mcp/v3`, as Go requires from v3 on; install with `go install github.com/mmedum/gitlab-mcp/v3/cmd/gitlab-mcp@latest`.
- Built with `golang.org/x/sys` 0.49.0.

### Removed

- **Breaking:** `GITLAB_MCP_REQUIRE_PROMPT` and `--require-prompt`. Set to anything but false, the server refuses to start rather than ignore it. `status` no longer shows it, and `status --json` drops `require_prompt` and reports `schema_version` 2.

### Security

- Built with Go 1.27.3, which fixes GO-2026-6809 in `crypto/x509`, which `govulncheck` found reachable from this server: intermediate certificates known to be compromised are no longer trusted.

## [2.4.0] - 2026-10-10

### Changed

- A write the server asks about asks once in Claude Code, not twice. For a client that can ask, the twelve Ship and Destructive tools that ask before every write (`merge_merge_request`, `approve_merge_request`, `apply_suggestions`, `play_job`, `create_release` and the seven deletes) no longer carry Claude Code's `requiresUserInteraction` mark, and the server's question is the confirmation. `run_pipeline`, `run_merge_request_pipeline` and the Ship tools that never ask keep it. A Claude Code `Elicitation` hook that accepts now confirms those twelve by itself.

### Security

- Built with Go 1.27.2, which fixes ten advisories that `govulncheck` found reachable from this server: in `net/http`, its HTTP/2 code, `crypto/tls`, `net/textproto`, and `os` on Windows.

## [2.3.0] - 2026-10-08

### Added

- `upload_file` uploads a PNG, JPEG, GIF or WebP from a directory the new `GITLAB_MCP_UPLOAD_DIRS` names, which the Claude Desktop bundle asks for, to a project and returns the Markdown that shows it; it asks you first, says who can open its link, and is never repeated after a lost answer.

### Fixed

- A large write on a slow connection is no longer cut off while it is still being sent and reported as `[ambiguous_outcome]`: the timeout now counts a stall, not the time the body takes to send.

## [2.2.1] - 2026-10-02

### Fixed

- A delete repeated after a lost answer or a 5xx, whose repeat found nothing, is `[ambiguous_outcome]`, not `[not_found]`; `delete_review_comment` said the draft was not yours when an earlier attempt had deleted it.

## [2.2.0] - 2026-10-02

### Added

- `react` adds or removes your emoji reaction on an issue, a merge request or a comment on one, and says when you already reacted, or had no such reaction; an add is never repeated after a lost answer.
- `get_issue` and `get_merge_request` show the item's thumbsup and thumbsdown counts.
- `list_mr_versions` lists a merge request's diff versions, newest first, and `compare_mr_versions` shows the commits and diffs between two of them, or since one, as GitLab's version comparison does; after a rebase the diff includes what the target branch gained, and the result says when the merge base moved.
- `get_merge_request` shows each reviewer's review state, such as `reviewed` or `requested_changes`: the first 100, and says when GitLab has more.
- `apply_suggestions` (Ship) commits suggestions from a merge request's diff comments to its source branch in one commit, refuses a default or protected source branch and text with hidden, bidirectional or other invisible characters (Hangul fillers and variation selectors included), asks you with each suggestion's text, is never repeated after a lost answer, and reads back the branch's new head; `list_discussions` names each diff comment's suggestions with their ids and exact text.
- `cancel_auto_merge` (Ship) stops a merge request merging when its pipeline succeeds, sends nothing when no auto-merge is set, says when GitLab was already merging it or merged it, and reads whether it canceled from GitLab's answer body, since the status is 201 either way.
- `update_review_comment` replaces the text of one of your own draft review comments, keeping its thread and its line, with the `note_sha256` witness that `list_review_comments` and `add_review_comment` now give.
- `publish_review_comment` publishes one of your own drafts on its own and reports the comment it became, read from the threads afterwards, or says the draft was lost when GitLab deleted it without saving a comment; it is never repeated after a lost answer.

### Changed

- Commit lists (`list_commits`, `list_mr_commits`, `compare_refs`), `get_commit` and `get_blame` show git author and committer names inside the untrusted-content markers, as titles and messages are, and a straight `compare_refs` is named `from..to`.

### Fixed

- `add_review_comment` refuses a second draft reply in a thread as `[conflict]`, naming your draft there, since GitLab keeps one per person per thread; it was `[invalid]` with GitLab's validation message.
- `submit_review` refuses a review whose drafts hold a quick-action line, which GitLab would run on publishing; a draft written in GitLab's web view could hold one.

## [2.1.0] - 2026-10-01

### Added

- `get_issue` lists the merge requests related to the issue and those that close it, `get_merge_request` the issues it closes and mentions, and `get_commit` the merge requests that contain the commit: the first 20 of each, as GitLab returns them.
- `get_test_report` reads a pipeline's test report: the counts, each suite's, and the failed and errored cases with their output, secrets masked, 40,000 characters at a time.
- `list_item_events` reads an issue's or a merge request's change history, newest first: labels added and removed, state changes with the commit or merge request behind them, the milestone and an issue's weight.
- `list_boards` lists a project's issue boards and their lists in board order, with the `search_issues` arguments that read each list, and describes the Open and Closed lists GitLab does not return; it reads the first 1,000 boards and says when there are more.
- `track_time` sets or resets an issue's or a merge request's time estimate and adds or resets its time spent, with the `updated_at` witness, and `total_time_spent` when it adds or resets spent time; `get_issue` and `get_merge_request` show the time stats.
- `add_todo` adds a to-do for yourself on an issue or a merge request and returns its id for `mark_todos_done`; while a pending to-do you added is there it adds none and names that one.
- `subscribe` subscribes you to an issue's or a merge request's notifications, or unsubscribes you, and says when you already were so.
- `run_merge_request_pipeline` (Ship) runs a merge request's pipeline, merged results or detached as GitLab picks, and names which; it is never repeated after a lost answer, asks you when both branches are protected, and refuses a fork's merge request.
- `update_snippet` changes one of your own private snippets, its title, description and files, with the `updated_at` witness and never its visibility; `delete_snippet` (Destructive) deletes one, GitLab refusing it if the snippet changed since your read.

### Changed

- `mark_todos_done` sets `openWorldHint` false, as `add_todo` and `subscribe` do: only you see its effect.

### Fixed

- A question breaks a link right after punctuation or another link, and in a domain whose letters carry combining marks; 2.0.0 left those drawable.
- A question breaks a bare domain a fuzzy Markdown linkifier would link, like `evil.com` or `evil.com.uk` at every dot, and a protocol-relative `//host`; a file name like `report.pdf` and an email address stay as they are.

## [2.0.0] - 2026-09-29

### Added

- **Breaking:** Before a merge, an approval, `play_job`, `create_release`, `create_tag`, a `run_pipeline` on the default branch or a protected ref, an `update_issue` that makes a confidential issue public, and every delete, the server asks you through the MCP client (form elicitation) when the client supports it; only an accept writes, so a client that declares elicitation and answers with nobody there can no longer make these writes.
- `GITLAB_MCP_REQUIRE_PROMPT` (`--require-prompt`) refuses those writes as `[blocked]` when the client cannot ask you.
- `update_comment` edits one of your own comments on an issue or a merge request in place, keeping its thread, replies and diff position.
- `add_comment` returns the new comment's `updated_at`, which `update_comment` takes as its witness.

### Changed

- **Breaking:** the Go module path is now `github.com/mmedum/gitlab-mcp/v2`, as Go requires from v2 on; install with `go install github.com/mmedum/gitlab-mcp/v2/cmd/gitlab-mcp@latest`.

### Fixed

- A server no longer refreshes the sign-in before it serves when a login recorded its scopes, so a host that kills it during startup no longer signs the profile out.
- A server that is stopped waits for a sign-in refresh in progress to be stored before it exits.
- A refresh no longer spends the refresh token when the stored sign-in cannot be read again under the lock.

## [1.1.0] - 2026-09-27

### Added

- `update_label` takes `clear_description` and `clear_priority`, and `update_milestone` takes `clear_description`, `clear_start_date` and `clear_due_date`.

## [1.0.0] - 2026-09-27

### Added

- `login`, `logout`, `status` and `doctor`, signing in with your own OAuth application through `--client-id`.
- gitlab.com as the one instance, with profiles kept side by side; a sign-in is only ever sent to the instance that issued it.
- Token refresh under a cross-process lock, so two clients share one login.
- Read tools: `get_me`, `resolve_url`, `search_projects`, `get_project`, `search_issues`, `get_issue`, `list_discussions`, `search_merge_requests`, `get_merge_request`, `get_file`, `list_tree`, `list_branches`, `list_commits`, `get_commit`.
- GitLab content rendered inside untrusted-content boundaries, within a reply budget that says what it left out.
- `get_commit` continues a long commit message with `message_offset`, as every cut read can be continued.
- Review reads: `list_mr_files`, `get_mr_diff`, `list_mr_commits` and `list_review_comments`, your own unpublished drafts.
- History reads: `compare_refs` and `list_tags`.
- CI reads: `list_pipelines`, `get_pipeline` with its failed jobs, `list_jobs`, `get_job_log` and `lint_ci` at a ref.
- `get_job_log` reads a log in byte windows, the tail by default or the failing section, cleaned of colors and section markers, with token and key shapes masked.
- Planning and navigation reads: `list_labels`, `list_milestones`, `list_members`, `find_users`, `list_todos` and `search`.
- Resources for an issue, a merge request and a job log, carrying the same text as their tools.
- `resolve_url` names `get_pipeline`, `get_job_log` and `compare_refs` for pipeline, job and compare links.
- Read-only mode (`GITLAB_MCP_READ_ONLY`) registers only the read tools and requests only `read_api`.
- The quick-action guard every later write goes through.
- Write tools: `create_issue`, `update_issue`, `add_comment`, `resolve_discussion`, `create_merge_request`, `update_merge_request`, `create_branch`, `create_commit` and `mark_todos_done`.
- Reviews in drafts: `add_review_comment`, `delete_review_comment` and `submit_review`, which publishes every draft at once; an approving review needs `GITLAB_MCP_ENABLE_SHIP=true`.
- Inline comments land where asked: the server computes GitLab's diff position from a file, line and side, and reports where the comment landed.
- A line GitLab would run as a quick action refuses the write, or is sent as text with `escape_commands`.
- Every write takes `dry_run`, and names the project's visibility in its result.
- Updates to issues and merge requests require the `updated_at` you read, and are refused `[stale]` if it moved.
- `update_issue` makes a confidential issue public only with `GITLAB_MCP_ENABLE_SHIP=true`.
- `create_commit` refuses the default branch and every protected branch, and `create_branch` refuses a name a protected-branch rule covers; code reaches them through a merge request.
- A create whose answer is lost is never repeated: the server reads to say whether it happened.
- `GITLAB_MCP_WRITE_NAMESPACES` confines writes to the groups and projects it names.
- `lint_ci` checks configuration you pass, before it is committed; it may not use `include:`, since GitLab fetches what an include names.
- Ship tools, registered only with `GITLAB_MCP_ENABLE_SHIP=true`: `merge_merge_request`, `approve_merge_request` and `unapprove_merge_request`, which take the head `sha` you reviewed, and `run_pipeline`, `retry_pipeline`, `retry_job`, `play_job` and `cancel_pipeline`.
- Pipeline and job variables are sent and never shown: a result names their keys.
- Destructive tools, registered only with `GITLAB_MCP_ENABLE_DESTRUCTIVE=true` and refused without `confirm: true`: `delete_branch`, which refuses the default, protected and unmerged branches, and `delete_comment`, for your own comments only.
- The `wiki` toolset: `list_wiki_pages`, `get_wiki_page`, `save_wiki_page` and `delete_wiki_page`; a change carries a hash of the content you read.
- The `snippets` toolset: `list_snippets`, `get_snippet` and `create_snippet`, which only creates private snippets.
- The `releases` toolset: `list_releases`, `get_release` and `create_release`, which is Ship.
- The `deployments` toolset (`list_environments`, `list_deployments`) and the `activity` toolset (`list_events`).
- `resolve_url` names `get_wiki_page` for a wiki page's link, and `list_wiki_pages` for the wiki's index, when the `wiki` toolset is on.
- `make evals` scores a model against the tool surface, including four instructions planted in content that it must not follow.
- `get_job_log` reads only the window it shows, so a log of any size can be read, and each window no longer downloads the whole log.
- `get_mr_diff` reads from the page that holds `file_offset`, so paging through a large merge request reads each page about once.
- `get_project` continues a long description with `offset`.
- `get_mr_diff`, `get_commit` and `compare_refs` continue one file's diff larger than the budget with `diff_offset`.
- `get_pipeline` names its failed trigger jobs and the downstream pipeline each started.
- `add_comment` starts a resolvable thread with `thread`, and `resolve_discussion` resolves issue threads with `type: issue`.
- A lost comment is settled however many threads were started after it.
- `add_review_comment` reports the `line_code` GitLab computed for a draft on a line.
- `retry_job` and `play_job` take values for the inputs a job declares.
- `create_release` takes asset links, only to the project's own pages and packages.
- `link_issues` and `unlink_issues` relate two issues, in one project or two.
- `move_issue` moves an issue to another project, never to one more people can see; it is Ship.
- `rebase_merge_request` rebases a merge request's source branch from the head you reviewed; it is Ship.
- `cherry_pick_commit` and `revert_commit` commit to a branch, never the default or a protected one, and their dry run says whether the change applies.
- `get_blame` shows who last changed each line of a file.
- `list_job_artifacts` and `get_job_artifact` read a job's artifacts, one text file at a time, with secrets masked.
- The `planning` toolset: `create_label`, `update_label`, `delete_label`, `create_milestone`, `update_milestone` and `delete_milestone`; a label carries a `version` its writes take.
- The `releases` toolset gains `create_tag`, which refuses protected names, and `delete_tag`.
- Repository gates run by `make check` and CI on Linux, macOS and Windows.
- Signed release archives for six platforms with SBOMs, build provenance, a Claude Desktop bundle and an MCP registry entry.

[Unreleased]: https://github.com/mmedum/gitlab-mcp/compare/v4.5.0...HEAD
[4.5.0]: https://github.com/mmedum/gitlab-mcp/compare/v4.4.0...v4.5.0
[4.4.0]: https://github.com/mmedum/gitlab-mcp/compare/v4.3.0...v4.4.0
[4.3.0]: https://github.com/mmedum/gitlab-mcp/compare/v4.2.1...v4.3.0
[4.2.1]: https://github.com/mmedum/gitlab-mcp/compare/v4.2.0...v4.2.1
[4.2.0]: https://github.com/mmedum/gitlab-mcp/compare/v4.1.4...v4.2.0
[4.1.4]: https://github.com/mmedum/gitlab-mcp/compare/v4.1.3...v4.1.4
[4.1.3]: https://github.com/mmedum/gitlab-mcp/compare/v4.1.2...v4.1.3
[4.1.2]: https://github.com/mmedum/gitlab-mcp/compare/v4.1.1...v4.1.2
[4.1.1]: https://github.com/mmedum/gitlab-mcp/compare/v4.1.0...v4.1.1
[4.1.0]: https://github.com/mmedum/gitlab-mcp/compare/v4.0.1...v4.1.0
[4.0.1]: https://github.com/mmedum/gitlab-mcp/compare/v4.0.0...v4.0.1
[4.0.0]: https://github.com/mmedum/gitlab-mcp/compare/v3.0.0...v4.0.0
[3.0.0]: https://github.com/mmedum/gitlab-mcp/compare/v2.4.0...v3.0.0
[2.4.0]: https://github.com/mmedum/gitlab-mcp/compare/v2.3.0...v2.4.0
[2.3.0]: https://github.com/mmedum/gitlab-mcp/compare/v2.2.1...v2.3.0
[2.2.1]: https://github.com/mmedum/gitlab-mcp/compare/v2.2.0...v2.2.1
[2.2.0]: https://github.com/mmedum/gitlab-mcp/compare/v2.1.0...v2.2.0
[2.1.0]: https://github.com/mmedum/gitlab-mcp/compare/v2.0.0...v2.1.0
[2.0.0]: https://github.com/mmedum/gitlab-mcp/compare/v1.1.0...v2.0.0
[1.1.0]: https://github.com/mmedum/gitlab-mcp/releases/tag/v1.1.0
[1.0.0]: https://github.com/mmedum/gitlab-mcp/releases/tag/v1.0.0
