cd /tmp
for sha in 714792195 3cd0be913 4e862717b 222326cc4 7e6375b25; do
  curl -s -m 60 "https://api.github.com/repos/RapidAI/MaClaw/commits/$sha" -o "pr/$sha.json"
  echo "$sha $(wc -c < pr/$sha.json)"
  sleep 1
done
tar czf /tmp/pr2.tgz pr
ls -la /tmp/pr2.tgz
