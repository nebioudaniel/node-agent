# Running the agent on Windows

Use **Task Scheduler**, not `sc.exe`. A service created with `sc.exe` runs as
`LocalSystem` (root-equivalent) and has no access to a normal user's profile or
models. The task below runs as the logged-in user at "Limited" run level.

1. Put the Windows binary and `llama-server.exe` somewhere stable, for example
   `%LOCALAPPDATA%\TeamCompute\node-agent.exe` and
   `C:\Tools\llama.cpp\llama-server.exe`.
2. Store the coordinator URL and join token as **user** environment variables
   (not system-wide, so other accounts cannot read them):

   ```powershell
   [Environment]::SetEnvironmentVariable("TC_COORDINATOR", "http://192.168.1.50:9090", "User")
   [Environment]::SetEnvironmentVariable("TC_TOKEN", "<join token>", "User")
   ```

3. Register the task (PowerShell, no admin required for a per-user task):

   ```powershell
   $exe = "$env:LOCALAPPDATA\TeamCompute\node-agent.exe"
   $data = "$env:LOCALAPPDATA\TeamCompute\data"
   $llama = "C:\Tools\llama.cpp\llama-server.exe"

   $action = New-ScheduledTaskAction -Execute $exe `
     -Argument "-data-dir `"$data`" -llama-server `"$llama`""
   $trigger = New-ScheduledTaskTrigger -AtLogOn
   $settings = New-ScheduledTaskSettingsSet -RestartCount 3 `
     -RestartInterval (New-TimeSpan -Minutes 1) -StartWhenAvailable
   $principal = New-ScheduledTaskPrincipal `
     -UserId "$env:USERDOMAIN\$env:USERNAME" -LogonType Interactive -RunLevel Limited

   Register-ScheduledTask -TaskName "TeamComputeAgent" -Action $action `
     -Trigger $trigger -Settings $settings -Principal $principal
   ```

4. Start it now: `Start-ScheduledTask -TaskName TeamComputeAgent`
5. Stop it: `Stop-ScheduledTask -TaskName TeamComputeAgent`
6. Remove it: `Unregister-ScheduledTask -TaskName TeamComputeAgent -Confirm:$false`

The task restarts the agent up to three times if it exits with a failure. It
does not start before the user logs in; for an unattended PC use a dedicated
normal user account and its logon trigger rather than LocalSystem.
