echo '=== node DNS/connect codegen ==='
getent hosts codegen.qianxin-inc.cn
timeout 10 curl -s -o /dev/null -w 'codegen status=%{http_code} connect=%{time_connect}s total=%{time_total}s\n' https://codegen.qianxin-inc.cn/api/v1/models 2>&1
