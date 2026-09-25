@echo off
rem Local (Windows) run without Docker: portable PostgreSQL + SCADA backend. UI: http://localhost:8090
cd /d %~dp0
.tools\pgsql\bin\pg_ctl -D .tools\pgdata status >nul 2>&1 || .tools\pgsql\bin\pg_ctl -D .tools\pgdata -l .tools\pgdata\server.log -w start
if not exist frontend\dist\index.html (cd frontend && call npx vite build && cd ..)
echo SCADA: http://localhost:8090
.tools\scada.exe -env secrets.env,.env
