@echo off
chcp 65001 >nul
cd /d "%~dp0"
set "PATH=%USERPROFILE%\sdk\go\bin;%PATH%"

if not exist agente.exe (
  echo Compilando o agente...
  go build -o agente.exe . || (echo Erro ao compilar. & pause & exit /b 1)
)

agente.exe
pause
