These are panyam/ci-actions's local-ci hook scripts, at bef0106 (v0.5.1). TestHookToRun pushes
through `pre-push`, which hands the commit to the daemon, and the daemon runs `local-ci.sh`.
`make refresh-devci-hook CI_ACTIONS=<checkout>` copies them again from a ci-actions checkout.
