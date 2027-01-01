@echo off
rem Starts the YourBook system from DOS. DOS and its files stay as they are:
rem switch the computer off and on to get back to DOS.
if not exist VMLINUZ goto where
echo.
echo YourBook starts now. Programs that are open in DOS are lost.
echo Press Ctrl+C to stay in DOS, or
pause
OBSTART
echo.
echo It did not start. Try again without EMM386 or another memory manager:
echo press F5 while DOS starts, then CD \YOURBOOK and YOURBOOK.
goto end
:where
echo Go to this folder first: CD \YOURBOOK
:end
