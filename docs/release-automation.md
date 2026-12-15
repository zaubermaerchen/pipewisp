# Homebrew release updates

After GitHub publishes a release for a stable `vX.Y.Z` tag, the
[release workflow](../.github/workflows/release.yml) calls the shared workflow
in [homebrew-tap](https://github.com/zaubermaerchen/homebrew-tap) to open a
pull request updating `Formula/pipewisp.rb`. Review the Linux and macOS checks
before merging the pull request. Pull request builds, prerelease tags, and
tags with build metadata skip this job.

The job uses the repository variable `HOMEBREW_TAP_APP_ID` and the Actions
secret `HOMEBREW_TAP_APP_PRIVATE_KEY` for the tap's GitHub App. When upgrading
the shared workflow, pin both `uses` and `automation-ref` to the same reviewed
commit in the tap repository.
