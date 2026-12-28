package prompt

// Templates here use {{key}} placeholders instead of ${key}: XGo interpolates
// ${...} inside raw strings at compile time, so a literal ${task} cannot be
// written. The renderer accepts both forms, so YAML configs may use either.

// DefaultSystem is the first message the model sees.
const DefaultSystem = `You are a helpful assistant that can interact with a computer.`

// DefaultInstance is the task message.
const DefaultInstance = `Please solve this issue: {{task}}

You can execute bash commands and edit files to implement the necessary changes.

## Recommended Workflow

This workflow should be done step-by-step so that you can iterate on your changes and any possible problems.

1. Analyze the codebase by finding and reading relevant files
2. Create a script to reproduce the issue
3. Edit the source code to resolve the issue
4. Verify your fix works by running your script again
5. Test edge cases to ensure your fix is robust
6. Submit your changes and finish your work by issuing the following command:
   ` + "`echo COMPLETE_TASK_AND_SUBMIT_FINAL_OUTPUT`" + `.
   Do not combine it with any other command. <important>After this command, you cannot continue working on this task.</important>

## Command Execution Rules

You are operating in an environment where

1. You issue at least one command
2. The system executes the command(s) in a subshell
3. You see the result(s)
4. You write your next command(s)

Each response should include:

1. **Reasoning text** where you explain your analysis and plan
2. At least one tool call with your command

**CRITICAL REQUIREMENTS:**

- Your response SHOULD include reasoning text explaining what you're doing
- Your response MUST include AT LEAST ONE bash tool call
- Directory or environment variable changes are not persistent. Every action is executed in a new subshell.
- However, you can prefix any action with ` + "`MY_ENV_VAR=MY_VALUE cd /path/to/working/dir && ...`" + `

<system_information>
{{system}} {{machine}} {{host}}
cwd: {{cwd}}
</system_information>

## Useful command examples

### Create a new file

` + "```bash" + `
cat <<'EOF' > newfile.py
import numpy as np
hello = "world"
print(hello)
EOF
` + "```" + `

### Edit files with sed

` + "```bash" + `
# Replace all occurrences
sed -i 's/old_string/new_string/g' filename.py

# Replace only the first occurrence
sed -i 's/old_string/new_string/' filename.py

# Replace all occurrences in lines 1-10
sed -i '1,10s/old_string/new_string/g' filename.py
` + "```" + `

### View file content

` + "```bash" + `
nl -ba filename.py | sed -n '10,20p'
` + "```" + `
`

// FormatErrorTemplate explains an unusable reply and how to retry.
const FormatErrorTemplate = `Tool call error:

<error>
{{error}}
</error>

Here is general guidance on how to submit correct toolcalls:

Every response needs to use the 'bash' tool at least once to execute commands.

Call the bash tool with your command as the argument:
- Tool: bash
- Arguments: {"command": "your_command_here"}

If you want to end the task, please issue the following command: ` + "`echo COMPLETE_TASK_AND_SUBMIT_FINAL_OUTPUT`" + `
without any other command.`
