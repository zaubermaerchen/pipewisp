# Release automation

## Immutable releases

The [release workflow](../.github/workflows/release.yml) requires an annotated
version tag and uses its annotation as the release notes. It passes all seven
archives and `SHA256SUMS` to one `gh release create --verify-tag --notes-from-tag`
invocation. GitHub CLI creates a draft, uploads the files, then publishes it.
Avoid editing the draft while the workflow is running.

GitHub locks the tag and assets at publication. This applies to releases
published after the repository setting was enabled. Earlier releases through
`v0.8.0` remain unchanged.

### Recover from an interrupted release

1. Wait for the Release run to finish. In GitHub Releases, check the exact tag
   and whether the release is still a draft. A failed run may already have
   published it.
2. If an incomplete draft belongs to that run, discard only the draft and
   keep the annotated tag. The workflow rejects an existing release. If no
   release exists, skip this cleanup.
3. For an unpublished version, resolve the failure and rerun **all jobs** of
   the original tag push. This rebuilds the archives even if the one-day
   Actions artifacts have expired.

If publication succeeded, retry only failed downstream jobs such as Homebrew.
To correct a published archive or checksum, commit the fix and push a new
annotated version tag. Mention the affected version in the new release notes.

### Verify publication

From a pipewisp checkout, set `tag` to the published version and run:

```sh
gh api "repos/{owner}/{repo}/releases/tags/$tag" \
  --jq '{immutable, assets: [.assets[].name]}'
gh release verify "$tag"
```

Check that `immutable` is true, the asset list contains `SHA256SUMS` and the
seven [documented archives](../README.md#download-releases), and the release
attestation verifies successfully. For a stable tag, also confirm that the
Homebrew job succeeded and opened the expected pull request.

## Homebrew release updates

After GitHub publishes a release for a stable `vX.Y.Z` tag, the
release workflow calls the shared workflow
in [homebrew-tap](https://github.com/zaubermaerchen/homebrew-tap) to open a
pull request updating `Formula/pipewisp.rb`. Review the Linux and macOS checks
before merging the pull request. Pull request builds, prerelease tags, and
tags with build metadata skip this job.

The job uses the repository variable `HOMEBREW_TAP_APP_ID` and the Actions
secret `HOMEBREW_TAP_APP_PRIVATE_KEY` for the tap's GitHub App. When upgrading
the shared workflow, pin both `uses` and `automation-ref` to the same reviewed
commit in the tap repository.
