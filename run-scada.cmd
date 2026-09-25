@echo off
rem ROBSTOR SCADA: autostart wrapper (Task Scheduler "ROBSTOR SCADA", at system startup, as SYSTEM).
rem Restarts scada.exe 10 s after any exit; log in logs\scada.log (rotated at 50 MB).
cd /d C:\SCADA
if not exist logs mkdir logs
:loop
for %%F in (logs\scada.log) do if %%~zF GTR 52428800 move /y logs\scada.log logs\scada.old.log >nul
echo [%date% %time%] start >> logs\scada.log
.tools\scada.exe -env secrets.env,.env >> logs\scada.log 2>&1
echo [%date% %time%] exit code %errorlevel%, restart in 10 s >> logs\scada.log
ping -n 11 127.0.0.1 >nul
goto loop
