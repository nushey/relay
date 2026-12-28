Output switch-model.gif
Source common.tape

Hide
Type "$RELAY_DEMO_CMD"
Enter
Wait+Screen /● ready/
Show
Sleep 700ms

Type "/"
Wait+Screen /Commands/
Sleep 900ms
Escape
Backspace
Sleep 300ms

Escape
Type@0ms "OQ"
Wait+Screen /Switch model/
Sleep 400ms
Type "claude-sonnet"
Wait+Screen /claude\/claude-sonnet-5-6/
Sleep 500ms
Enter

Wait+Screen /Effort · claude\/claude-sonnet-5-6/
Sleep 400ms
Down
Sleep 250ms
Down
Sleep 350ms
Enter

Wait+Screen /Switched to claude\/claude-sonnet-5-6/
Sleep 600ms

Shift+Tab
Wait+Screen /auto/
Sleep 700ms

Type "/mcp"
Sleep 300ms
Enter
Wait+Screen /context-manager/
Sleep 1200ms

Type "Summarize the race condition in limiter/bucket.go"
Sleep 300ms
Enter

Wait+Screen /missing a lock/
Sleep 2500ms
