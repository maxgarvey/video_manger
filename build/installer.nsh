; Extra installer steps, included by electron-builder.

!macro customInit
  ; The background server would otherwise keep its files locked on upgrade.
  nsExec::Exec 'taskkill /F /IM video_manger.exe'
!macroend

!macro customInstall
  ; Let devices on the local network (the Roku) reach the server, nobody else.
  nsExec::Exec 'netsh advfirewall firewall delete rule name="Video Manger"'
  nsExec::Exec 'netsh advfirewall firewall add rule name="Video Manger" dir=in action=allow program="$INSTDIR\resources\video_manger.exe" remoteip=localsubnet profile=any enable=yes'
!macroend

!macro customUnInstall
  nsExec::Exec 'netsh advfirewall firewall delete rule name="Video Manger"'
!macroend
