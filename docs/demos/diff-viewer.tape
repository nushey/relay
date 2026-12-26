Output diff-viewer.gif
Source common.tape

Hide
Type "$RELAY_DEMO_CMD"
Enter
Wait+Screen /● ready/
Show
Sleep 600ms

Type "/diff"
Sleep 300ms
Enter
Wait+Screen /Changes · feat\/rate-limit/
Sleep 800ms

Down
Sleep 400ms
Enter
Wait+Screen /Side by side/
Sleep 1800ms

Type "f"
Sleep 1400ms

Tab
Wait+Screen /New file/
Sleep 1300ms

Tab
Wait+Screen /Old file/
Sleep 1100ms

Tab
Wait+Screen /Side by side/
Sleep 900ms

Escape
Wait+Screen /Changes · feat\/rate-limit/
Sleep 700ms

Escape
Wait+Screen /● ready/
Sleep 600ms
