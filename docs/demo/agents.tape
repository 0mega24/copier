# Two agents: one leaves proof and is gone, the other one waits for it. make demo.
Output docs/demo/agents.gif
Source docs/demo/theme.tape
Set Shell "bash"
Set Width 1200
Set Height 640

Hide
Type "bash docs/demo/agents.sh" Enter
Sleep 3s
Show

Sleep 500ms
Type "copier paste --after 1 > proof.png && file proof.png" Sleep 500ms Enter
Sleep 1500ms
Ctrl+B
Up
Sleep 700ms
Type "copier copy --note 'login test passed' --file login.png" Sleep 500ms Enter
Sleep 2500ms
Ctrl+B
Down
Sleep 500ms
Type "copier history" Sleep 300ms Enter
Sleep 5s
Hide
