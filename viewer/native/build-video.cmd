@echo off
call "%~1\VC\Auxiliary\Build\vcvars64.bat" >nul
if errorlevel 1 exit /b 1
cl /nologo /std:c++17 /O2 /EHsc /MT /LD video_win.cpp /Fo"%~2\video.obj" /Fe"%~2\opsview-video.dll" /link /IMPLIB:"%~2\video.lib" d3d11.lib dxgi.lib ole32.lib mfplat.lib mfuuid.lib wmcodecdspuuid.lib dxguid.lib uuid.lib
exit /b %errorlevel%
