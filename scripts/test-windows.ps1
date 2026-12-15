# Exercise Windows-only behavior and the same recovery paths on native Windows.
$ErrorActionPreference = "Stop"
$env:CGO_ENABLED = "0"
$cases = [ordered]@{
  "agent" = "TestHydrateWindowsPATHFindsPackageManagerCLIs|TestDetectWindowsCodex|TestACPCLIWindowsLaunchers|TestCommonWindowsCLIDirsIncludesStandardToolchains|TestEnsureWindowsPATHEXTAddsMissingExecutableExts"
  "ui" = "TestParseWindowsFileRef|TestWindowsBackgroundCommandsAreWindowless"
  "process" = "TestShellCommandUsesWindowsShell|TestPOSIXShellFromGitInstallation"
  "updater" = "TestCheckDownloadVerifyAndStageMacOSBundle|TestStageUpdateTarGzAndDetectAppBundle|TestStableChannelFiltersCandidates|TestCheckRejectsDuplicateAssets|TestManifestRequiresOneExactEntry|TestDownloadFailureKeepsPreviousArchive"
  "storage" = "TestWorkspaceNativePath|TestMigrateAndDowngrade|TestBackupRestoreOfflineLayouts|TestBackupLockAndNewDirectoryRequired"
  "pluginhost/store" = "TestSQLiteStoreMultiConnectionWALConcurrency"
  "core" = "TestWorkflowPauseDrainsLiveTurnAndReleasesHost|TestWorkflowPauseWhileRunningCanResumeOrStop|TestWorkflowPauseConcurrentResumeAndCancel"
  "core/workflow" = "TestPausePreservesRetryCycle|TestPauseDrainsParallelBranchesWithoutReplayingFailures"
  "remote" = "TestRunWorkspaceCLIBackupRestore|TestWorkflowListConcurrentDevices|TestWorkflowPairedDevices|TestWorkflowPushAndSSEShareTerminalIdentity|TestWorkflowCLIHostExecutionAndCancellation"
}
foreach ($package in $cases.Keys) {
    $pattern = "^(" + $cases[$package] + ")$"
    $result = go test -count=1 -timeout=120s -v -run $pattern "./internal/$package"
    $code = $LASTEXITCODE
    $result | Write-Output
    if ($code -ne 0) { throw "Test failed in $package ($code)" }
    foreach ($case in $cases[$package].Split('|')) {
        if (-not ($result -match "^--- PASS: $case ")) { throw "Missing or skipped $case" }
    }
}
