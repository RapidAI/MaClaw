# Hub / HubCenter baseline capture

- Captured at: 2026-12-19T05:20:32Z
- Host: znsoftpc (windows/amd64, NumCPU=16)
- Profile seconds: 2
- Output directory: C:\Users\ma139\AppData\Local\Temp\hubperf-live2-c4a6137e\baseline-out

## Profiles

| Service | Kind | File | Bytes | Error |
|---|---|---|---:|---|
| hub | cpu | hub-cpu.pb.gz | 2516 |  |
| hub | heap | hub-heap.pb.gz | 11799 |  |
| hub | allocs | hub-allocs.pb.gz | 12217 |  |
| hub | goroutine | hub-goroutine.txt | 24665 |  |
| hubcenter | cpu | hubcenter-cpu.pb.gz | 8388 |  |
| hubcenter | heap | hubcenter-heap.pb.gz | 9798 |  |
| hubcenter | allocs | hubcenter-allocs.pb.gz | 9799 |  |
| hubcenter | goroutine | hubcenter-goroutine.txt | 17721 |  |

## Processes

| Service | PID | RSS bytes | Peak RSS bytes | Private bytes | Threads | GOMAXPROCS env | Error |
|---|---:|---:|---:|---:|---:|---|---|
| hub | 28396 | 63279104 | 63279104 | 89821184 | 20 |  |  |
| hubcenter | 4152 | 1875251200 | 1875251200 | 1264787456 | 26 |  |  |

## SQLite files

| Service | DB bytes | WAL bytes | SHM bytes | Path |
|---|---:|---:|---:|---|
| hub | 1937408 | 8248272 | 32768 | C:\Users\ma139\AppData\Local\Temp\hubperf-live2-c4a6137e\hub.db |
| hubcenter | 4096 | 4470232 | 32768 | C:\Users\ma139\AppData\Local\Temp\hubperf-live2-c4a6137e\hubcenter.db |

## HubCenter maintenance log

- Log: C:\Users\ma139\AppData\Local\Temp\hubperf-live2-c4a6137e\hc-stderr.log
- Matched lines: 1
- Parsed samples: 1
- Malformed lines: 0
- Raw maintenance lines: C:\Users\ma139\AppData\Local\Temp\hubperf-live2-c4a6137e\baseline-out\hubcenter-maintenance.log
- First: file_bytes=4096 wal_bytes=4461992 freelist_pages=0 pending_ops=0
- Last: file_bytes=4096 wal_bytes=4461992 freelist_pages=0 pending_ops=0

## Notes

- Target process GOMAXPROCS is recorded from /proc/<pid>/environ on Linux when present; otherwise the Go default equals host NumCPU (record the operator override manually if set by a service manager).
- On Windows, RSS is WorkingSet64 and includes resident memory-mapped pages (for example a local embedding-model GGUF mmap in hubcenter); compare it with the heap profile before attributing the working set to the Go heap.
