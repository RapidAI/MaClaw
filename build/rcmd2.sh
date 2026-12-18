echo '=== work container inspect ==='
docker inspect maclaw-work-8dd765c4707f484e --format 'Created={{.Created}} RestartCount={{.RestartCount}} StartedAt={{.State.StartedAt}} Status={{.State.Status}} ExitCode={{.State.ExitCode}} OOM={{.State.OOMKilled}} Image={{.Image}}'
echo '=== desktop container inspect ==='
docker inspect maclaw-desktop-8dd765c4707f484e --format 'Created={{.Created}} RestartCount={{.RestartCount}} StartedAt={{.State.StartedAt}} Status={{.State.Status}} OOM={{.State.OOMKilled}}'
echo '=== work logs (last 60) ==='
docker logs --tail 60 maclaw-work-8dd765c4707f484e 2>&1 | tail -60
echo '=== desktop logs (last 40) ==='
docker logs --tail 40 maclaw-desktop-8dd765c4707f484e 2>&1 | tail -40
echo '=== grep 北京天气 in docker logs ==='
docker logs maclaw-work-8dd765c4707f484e 2>&1 | grep -n '北京天气' | tail -10
docker logs maclaw-desktop-8dd765c4707f484e 2>&1 | grep -n '北京天气' | tail -10
echo '=== files inside work container ==='
docker exec maclaw-work-8dd765c4707f484e bash -lc 'ls -la /root/.maclaw 2>/dev/null | head -20; ls -la /root/.maclaw/logs 2>/dev/null | head -20; ls -la /var/log 2>/dev/null | head -20' 2>&1 | head -50
