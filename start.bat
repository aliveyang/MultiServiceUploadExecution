@echo off
chcp 65001 >nul
setlocal enabledelayedexpansion

title 启动内网多服务发布台 [后台服务]

set "APP_DIR=%~dp0"
cd /d "%APP_DIR%"

set "EXE_NAME=deploy.exe"
set "LOG_FILE=%APP_DIR%deploy.log"
set "PID_FILE=%APP_DIR%deploy.pid"

echo ====================================================
echo   EasyDeploy 内网多服务发布台 - 启动
echo ====================================================

if not exist "%APP_DIR%%EXE_NAME%" (
    echo [错误] 未在当前目录下找到 %EXE_NAME%，请先构建或确认文件存在。
    pause >nul
    exit /b 1
)

if exist "%PID_FILE%" (
    set /p OLD_PID=<"%PID_FILE%"
    if defined OLD_PID (
        tasklist /FI "PID eq !OLD_PID!" 2>nul | findstr /I "!OLD_PID!" >nul
        if !errorlevel! equ 0 (
            echo [提示] 服务已在后台运行中 [PID: !OLD_PID!]。
            echo 访问地址: http://127.0.0.1:8080
            goto :END
        )
    )
    del /f /q "%PID_FILE%" >nul 2>&1
)

echo 正在后台静默启动 Web 发布台...
powershell -NoProfile -ExecutionPolicy Bypass -Command ^
    "$p = Start-Process -FilePath '%APP_DIR%%EXE_NAME%' -ArgumentList 'web' -WorkingDirectory '%APP_DIR%' -RedirectStandardOutput '%LOG_FILE%' -RedirectStandardError '%APP_DIR%deploy_err.log' -WindowStyle Hidden -PassThru; if ($p) { $p.Id | Out-File -FilePath '%PID_FILE%' -Encoding ascii }"

ping 127.0.0.1 -n 3 >nul

if exist "%PID_FILE%" (
    set /p NEW_PID=<"%PID_FILE%"
    tasklist /FI "PID eq !NEW_PID!" 2>nul | findstr /I "!NEW_PID!" >nul
    if !errorlevel! equ 0 (
        echo [成功] 服务已在后台启动！[PID: !NEW_PID!]
        echo 访问地址: http://127.0.0.1:8080
        start http://127.0.0.1:8080
        goto :END
    )
)

echo [错误] 启动失败，请查看 %LOG_FILE%
:END
ping 127.0.0.1 -n 2 >nul
exit /b 0
