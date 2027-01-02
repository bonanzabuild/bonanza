# Contributing to Bonanza

## Pull requests

- One logical change per PR, on its own branch cut from `main`.
- Check open PRs first. If one already addresses your use case, help evolve it instead of opening another: review it, or offer your changes to its author.
- Keep the commit history clean. The commits are a logical sequence that builds up the change, not a record of how it came about:
  - Refactoring first (renames, moving code between files), so that every change in behaviour is a commit of its own.
  - No fix-up commits for your own work ("Fix crash in the code I just wrote"). Fold the fix into the commit that introduced the code.
  - No merge commits. Rebase onto `main` to bring a PR up to date, and force-push.
  - Every commit builds and passes `bazel test //...`.
- Address review comments the same way: amend the commit they apply to and force-push.
- After each round of changes, review the whole PR against `main` again, not just what you changed. Remove what the change as a whole no longer needs, such as interface methods, fields, helpers or options that only an earlier version of it used.
- Weigh review comments on their merits instead of applying every suggestion as given. Check each one against the alternatives and the rest of the design, and converge with the reviewer on the best solution. Where a better one exists, push back.
- PRs with a clean history are rebased onto `main` as they are. Others are squashed.
- When a PR needs the maintainer's attention (ready for review, or review comments addressed), assign it to them. They assign it back when they need your input.

## Descriptions and replies

- Say what was broken, how to reproduce it and what changed. Include the failing output when there is one.
- Point out changes to `.pr` and `.proto` files. They show how the change works, and are reviewed first.
- Replies are short.
  - A requested change that was pushed needs no reply: resolve the thread. Otherwise reply "Done.", adding the motivation only if it differs from the reviewer's.
  - When pushing back, say why: give the concrete trade-off, and offer to do it separately.

## Design

- **Review adversarially.** Before pushing a change or a reply, look for the strongest argument against it and for the design that would replace it. Aim for the best solution, not the first one or the most agreeable one.
- **Prefer the simpler design.** If a simpler design meets the requirements, choose it over a more elaborate one, and say in the description which alternatives you rejected and why.
- **Get the `.pr` changes right first.** If the data model is wrong, the rest of the PR is too. Document ordering and uniqueness guarantees there. A message that several keys share is top-level, not nested in one of them.
- **Refactoring is encouraged.** If Bonanza's design contains a mistake, correct it, even if that takes rigorous changes. The code should look like it was written from a clean slate, not like workarounds stacked on top of each other.
- **Check `main` first.** Before fixing a bug, check whether it has been fixed already, and drop changes that a rebase made redundant.
- **Be compatible with definitions, not with how Bazel executes them.** Implement what the documentation requires, without copying misfeatures such as shell wrappers. Keep what real code relies on, such as the environment variables Bazel sets for tests.
- **Fix callers rather than adding shims.** For deprecated, undocumented or rarely used Bazel APIs, send the fix to the ruleset (see "Supporting a Bazel feature").
- **Don't trade core properties for a ruleset quirk.** Deterministic encodings and caching come first.
- **Give every value exactly one encoding.** Prefer structured representations over escape syntax, and fold special cases into the general form. Use a `oneof` for mutually exclusive fields, but don't give an unset `oneof` a meaning of its own: once a new case is added, it would be interpreted as being unset. Until Bonanza makes releases, its components are upgraded together and stored data may be discarded, so changes don't need to stay compatible: use the natural field numbers, and don't reserve or renumber fields, keep old fields or messages, or add migrations.
- **Derive, don't hand-maintain.** If data already exists in the tree, generate from it.
- **Finish the sweep.** When a general mechanism replaces special cases, remove them in the same change.
- **No arbitrary restrictions.** Don't limit a mechanism to some cases, such as some kinds of targets or types of workers, when it works for all of them. Don't add checks that only forbid something.
- **Put an invariant in one place**, so that it holds on every code path.
- **Keep the invariants of existing code.** Types and functions often exist to guarantee something, such as a value only being constructed after it has been validated. Don't add a way around such a guarantee. If a change needs different behaviour, make the difference visible in the types, so it is clear where and why the guarantee doesn't hold.
- **Fail on bugs.** When a check finds a bug, such as leaked metadata or a broken invariant, fix the code that has it, rather than letting the build continue past it.
- **Leave a TODO for known future concerns**, rather than ignoring them.

## Code

- **Lists:** if they can become large, store them as B-trees, using the list type that already exists for the data.
  - Build them with `btree.NewBuilder()`, `PushLeaf()` in sorted order and `FinalizeList()`.
  - Encode them with the encoders of whoever reads them: action encoders for anything a worker reads, analysis encoders for analysis values.
  - Look up by key with `btree.Find()` and a first-key summary. Use `sort.Find()` on sorted repeated fields. No linear scans for common lookups.
  - Pass a list on by embedding it (`model_core.Patch(e, model_core.Nested(...))`), not by decoding and rebuilding it.
- **Compute functions:**
  - Give expensive, reusable work a function of its own, keyed by its inputs only.
  - Request all dependencies at the top, and return `evaluation.ErrMissingDependency` once, after all of them have been requested.
- **Call primitives directly.** Don't wrap a single library call in a helper just to rename it. Factor code out only when several callers share it, or when it carries an invariant.
- **Keep interfaces minimal.** A method that only the implementation calls is an implementation detail, not part of the interface. Don't add methods or RPCs that nothing calls, and remove ones that another replaces.
- **Implement things once.** Use the existing helpers, such as `util.Must()`, and extend existing types, functions and messages rather than adding parallel ones.
- **Respect layering.** Pass data through explicit APIs, not `context.WithValue()`. Add cross-cutting concerns such as metrics as decorators (like `MetricsBlobAccess`) or in the type that owns them, behind a narrow interface.
- **Names say what a thing is**, and follow the conventions around them: a B-tree node is a `FooNode`, a type that returns a `CreatedObject` is a `FooCreator`, and the `Deterministic`/`Keyed` prefixes are kept. Put units in names, as in `SizeBytes`.
- **Types, not strings:** parse labels and paths into their types where they enter, and work on those instead of joining or splitting strings. For maps that take composite keys, use structs. Don't use string concatenation.
  - Paths: use `pkg/filesystem/path` and `model_starlark.PathResolver`, not Go's `path` or `path/filepath`.
- **Comments** say what the code they're attached to does and why, in few words.
  - Don't restate details of other code; they go stale.
  - Never narrate how the code got here. That belongs in the commit message.

## Supporting a Bazel feature

Bonanza supports a missing builtin, attribute or behaviour if it is widespread. If it is rare, and its callers' code would get nicer without it, the callers get fixed instead. The same applies to the details of a behaviour: before copying or departing from how Bazel does something, research it rather than assume.

Compare against the latest Bazel release and against Bazel's main branch. Where they differ, follow main if the change is already decided there (a flipped `--incompatible_*` default, or a release candidate), and say which one you followed.

1. **Status:** is it documented on bazel.build, deprecated, or behind an `--incompatible_*` flag? Undocumented counts against it as much as deprecated. For details of a behaviour, read how Bazel's source implements it.
2. **Reach:** count distinct repositories that use it on GitHub, excluding copies of Bazel's own source, plus what real builds pull into `external/`. For details of a behaviour, check whether any of them rely on it.
3. **Decide:**
   - Widespread or irreplaceable: implement it.
   - Otherwise: send fixes upstream, carry a patch meanwhile, and keep the PR open as a tracking issue until the fix lands.
4. **Show the evidence** in the PR description: the status, the search with its counts, and links to fixes sent upstream.
5. **Mark deliberate deviations.** Where Bonanza behaves differently from Bazel on purpose, say so where it happens ("Unlike Bazel, …", and why), and in the commit message.

## Before pushing

- Run `bazel run @com_github_buildbarn_bb_storage//tools:reformat`. It formats Go, BUILD and proto files, runs Gazelle and regenerates the checked-in `*.pb.go` files. Commit what it changes.
- Run `bazel test //...`.
