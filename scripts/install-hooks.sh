#!/bin/bash

set -eu
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

cd "$SCRIPT_DIR/.."
if [[ ! -e .git ]]; then
    echo "Install hooks from a Git working copy." >&2
    exit 1
fi
case "$OSTYPE" in
    msys*|cygwin*) exec git config --local core.hooksPath scripts/hooks ;;
esac
HOOK_DIR=$(git rev-parse --git-path hooks)

# 创建符号链接
ln -sf "$SCRIPT_DIR/hooks/pre-commit" "$HOOK_DIR/pre-commit"
ln -sf "$SCRIPT_DIR/hooks/commit-msg" "$HOOK_DIR/commit-msg"

# 确保 hook 脚本有执行权限
chmod +x "$SCRIPT_DIR/hooks/pre-commit"
chmod +x "$SCRIPT_DIR/hooks/commit-msg"

echo "Git hooks installed successfully!"
