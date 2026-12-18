"""本次发布的只读观察。只输出聚合数据，不记录请求参数、凭据、设备标识或图片。"""
from collections import Counter
from datetime import datetime
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import urllib.request

os.umask(0o077)
root = Path('/www/gowvp-upgrade')
cut = '20261218-121658'
report = root/'reports'/cut
source = root/'backups'/(cut+'-final')/'data'
target = root/'instances'/cut/'data'
if (root/'current-cut').read_text().strip() != cut:
    raise SystemExit('观察批次已变更')


def command(*args):
    return subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                          timeout=12, text=True).stdout.strip()


def database(folder):
    return sqlite3.connect((folder/'data.db').as_uri()+'?mode=ro', uri=True)


result = {'time': datetime.now().astimezone().isoformat(timespec='seconds'),
          'gateway': command('systemctl', 'is-active', 'owl-gateway.service'),
          'containers': command('docker', 'inspect', '-f', '{{.Name}} {{.State.Status}} {{.RestartCount}} {{.Image}}',
                                'gowvp_001', 'gowvp_001_next')}
try:
    health = json.load(urllib.request.urlopen('http://127.0.0.1:15123/health', timeout=5))
    result['build'] = health.get('git_hash')
except (OSError, ValueError):
    result['build'] = 'unavailable'
old, db = database(source), database(target)
baseline = set(old.execute('select id,device_id from devices where is_online=1'))
current = set(db.execute('select id,device_id from devices where is_online=1'))
result['baseline_online'] = len(baseline & current)
result['total_online'] = len(current)
result['local'] = db.execute("select status from media_servers where id='local'").fetchone()
result['online_channels'] = db.execute('select count(*) from channels where is_online=1').fetchone()[0]
result['last_hour_heartbeat_devices'] = db.execute("""select count(distinct device_id) from device_history_records
    where kind='heartbeat' and datetime(recorded_at)>=datetime('now','-1 hour')""").fetchone()[0]
result['database_bytes'] = (target/'data.db').stat().st_size
result['available_bytes'] = os.statvfs(target).f_bavail * os.statvfs(target).f_frsize
counts = Counter()
log = target/'logs/app.log'
if log.exists():
    with log.open('rb') as file:
        file.seek(max(0, log.stat().st_size-16*1024*1024))
        for line in file:
            try:
                row = json.loads(line)
            except ValueError:
                continue
            if not isinstance(row, dict) or not isinstance(row.get('statuscode'), int):
                continue
            path = str(row.get('path', '')).split('?')[0]
            kind = path.split('/')[-1]
            if kind not in ('login','key','channels','devices','play','ptz','snapshot'):
                kind = 'flv' if path.endswith('.flv') else 'other'
            counts[f"{kind} {row['statuscode']}"] += 1
result['recent_http_sample'] = dict(counts)
label = sys.argv[1]
if label not in ('initial','1h','25h','43h','73h'):
    raise SystemExit('未知采样点')
(report/f'observe-{label}.json').write_text(json.dumps(result, ensure_ascii=False, indent=2)+'\n')
