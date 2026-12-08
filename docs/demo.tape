# Records docs/demo.gif with VHS (https://github.com/charmbracelet/vhs) by
# replaying docs/demo-transcript.json, a real `claude -p` session captured by
# scripts/demo. Run scripts/demo/record.sh instead of this file directly: it
# builds bin/demo-replay and starts VHS from its Docker image.

Output docs/demo.gif

Set Shell "bash"
Set FontFamily "JetBrains Mono"
Set FontSize 16
Set LineHeight 1.2
Set Width 1200
Set Height 920
Set Padding 24
Set Theme "Catppuccin Mocha"
Set Framerate 12
Set TypingSpeed 0
Set CursorBlink false

Hide
Type "clear && bin/demo-replay replay -width 108 docs/demo-transcript.json"
Enter
Sleep 500ms
Show

# The replay ends on the closing screen and keeps it for a few seconds.
Wait+Screen@300s /never change it/
Sleep 4s
