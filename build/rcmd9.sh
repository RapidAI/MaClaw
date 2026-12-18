cd /opt/maclaw-src
echo '=== keepUndecidedOrder definitions ==='
grep -rn "keepUndecidedOrder" corelib/agentservice/ | head -20
echo '=== 开工 hits in agentservice ==='
grep -rn "开工" corelib/agentservice/*.go | grep -v _test | head -20
echo '=== local classify path ==='
grep -n "skipLocal|classifyIntakeLocal|localClassify|func (s \*Service) classifyIntake" corelib/agentservice/bot_intake.go | head -30
