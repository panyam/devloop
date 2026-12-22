These are panyam/ci-actions's local-ci hook scripts, at bd9f9b1 (after v0.6.3). TestHookToRun pushes
through `pre-push`, which hands the commit to the daemon, and the daemon runs `local-ci.sh`.
`make refresh-devci-hook CI_ACTIONS=<checkout>` copies them again from a ci-actions checkout.
