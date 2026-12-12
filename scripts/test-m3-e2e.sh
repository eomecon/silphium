#!/bin/bash
# M3 end-to-end test: create a temp git repo, ask silphium to modify README,
# verify the change and check the database.

set -e

# Create a temp directory
TMPDIR=$(mktemp -d)
echo "Working in: $TMPDIR"

# Initialize a git repo
cd "$TMPDIR"
git init -q
git config user.email "test@example.com"
git config user.name "Test User"

# Create a README
cat > README.md <<'EOF'
# Test Project

A simple test project.
EOF

git add README.md
git commit -q -m "Initial commit"

echo "=== Initial README ==="
cat README.md
echo ""

# Run silphium with scripted input
# We'll ask it to add build instructions, confirm twice, reject once
echo "=== Running silphium ==="
cd /Users/hoofor/code/github/eomecon/silphium

# Use expect-like input via here-doc
# The flow: ask to modify README, confirm first command, reject second, confirm third
./bin/silphium chat --new <<EOF
给 README 补一句构建说明
y
n
太危险了
y
/exit
EOF

echo ""
echo "=== Final README ==="
cd "$TMPDIR"
cat README.md
echo ""

echo "=== Git log ==="
git log --oneline

echo ""
echo "=== Checking database ==="
# Query task_run and run_event
bin=$(scripts/install-surreal.sh)
printf "SELECT id, session, turn, instruction, workdir, status, steps FROM task_run ORDER BY started_at DESC LIMIT 3;\n" | (cd var/tmp && "$bin" sql -e ws://127.0.0.1:8000 -u root -p root --ns silphium --db main --pretty) 2>&1 | tail -30

echo ""
echo "=== run_event sample ==="
printf "SELECT id, run, seq, type, payload FROM run_event ORDER BY created_at DESC LIMIT 10;\n" | (cd var/tmp && "$bin" sql -e ws://127.0.0.1:8000 -u root -p root --ns silphium --db main --pretty) 2>&1 | tail -40

# Cleanup
cd /
rm -rf "$TMPDIR"
echo ""
echo "Test complete."
