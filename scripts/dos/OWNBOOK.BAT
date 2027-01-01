@echo off
rem Starts the Ownbook system from DOS. DOS and its files stay as they are:
rem switch the computer off and on to get back to DOS.
if not exist VMLINUZ goto where
echo.
echo Ownbook starts now. Programs that are open in DOS are lost.
echo Press Ctrl+C to stay in DOS, or
pause
LOADLIN @START.TXT
echo.
echo It did not start. Try again without EMM386 or another memory manager:
echo press F5 while DOS starts, then CD \OWNBOOK and OWNBOOK.
goto end
:where
echo Go to this folder first: CD \OWNBOOK
:end
