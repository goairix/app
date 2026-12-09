@echo off
setlocal DisableDelayedExpansion
if not exist "%~dp0..\.git" (
    echo Install hooks from a Git working copy. 1>&2
    exit /b 1
)
git -C "%~dp0.." config --local core.hooksPath scripts/hooks
exit /b %errorlevel%
