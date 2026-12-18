cd /opt/maclaw-src
echo '===== undecidedOrderReplyForLang ====='
grep -n "undecidedOrderReplyForLang" corelib/agentservice/*.go | head
awk '/func undecidedOrderReplyForLang/,/^}/' corelib/agentservice/bot_intake.go
echo '===== desktopbot.UndecidedChatReply ====='
grep -rn "func UndecidedChatReply" corelib/desktopbot/ | head
awk '/func UndecidedChatReply/,/^}/' corelib/desktopbot/*.go | head -40
echo '===== where is UndecidedChatReply text ====='
grep -rn "开工" corelib/desktopbot/*.go | grep -v _test | head -10
