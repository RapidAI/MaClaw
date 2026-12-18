echo '=== desktop container processes ==='
docker exec maclaw-desktop-8dd765c4707f484e bash -lc 'ps aux | head -40' 2>&1 | head -45
echo '=== desktop container maclaw dirs ==='
docker exec maclaw-desktop-8dd765c4707f484e bash -lc 'ls -la /root/.maclaw 2>/dev/null | head -25; echo ---; ls -la /root/.maclaw/logs 2>/dev/null | head -25; echo ---; ls -la /home/*/.maclaw 2>/dev/null | head -25' 2>&1 | head -60
echo '=== desktopd state dir ==='
ls -laR /var/lib/maclaw/desktopd 2>/dev/null | head -60
echo '=== listeners on node ==='
ss -ltnp 2>/dev/null | head -30
