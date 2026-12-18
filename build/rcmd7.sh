cd /tmp
mkdir -p pr
for sha in 34ef68cb7 11008c450 4607b7be1 abd7beba7 8016d51bc b1bda9f27 3b4b02e16; do
  curl -s -m 60 "https://api.github.com/repos/RapidAI/MaClaw/commits/$sha" -o "pr/$sha.json"
  echo "$sha $(wc -c < pr/$sha.json)"
  sleep 1
done
