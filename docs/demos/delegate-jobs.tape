Output delegate-jobs.gif
Source common.tape

Hide
Type "$RELAY_DEMO_CMD"
Enter
Wait+Screen /● ready/
Show
Sleep 500ms

Type "Delegate: claude fixes Allow() (write) and agy reviews tests (read)."
Sleep 300ms
Enter

Wait+Screen /Queued 2 parallel delegations/
Wait+Screen /running/
Sleep 1800ms

Escape
Type@0ms "OR"
Wait+Screen /Job job-2/
Sleep 2200ms

Escape
Type@0ms "OR"
Wait+Screen /Job job-1/
Sleep 2200ms

Escape
Wait+Screen /Batch finished/
Sleep 3800ms
