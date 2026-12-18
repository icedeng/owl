"""仅在 prod3 的离线实例副本执行。原始备份以只读方式打开。"""
import base64
import hashlib
import hmac
import json
import os
from pathlib import Path
import re
import sqlite3
import sys
import tomllib

ROOT = Path('/www/gowvp-upgrade')


def require(ok, what):
    if not ok:
        raise SystemExit('停止迁移 ' + what)


def read_config(directory):
    return tomllib.loads((directory/'config.toml').read_text())


def rows(db, sql):
    return list(db.execute(sql))


def integrity(db):
    require(rows(db, 'PRAGMA integrity_check') == [('ok',)] and not rows(db, 'PRAGMA foreign_key_check'), 'SQLite 完整性')


def verify(old, new, src, dst):
    require(sorted(rows(new, 'select version from versions')) == [('0.0.23',), ('0.0.36',)], '目标版本')
    for table, fields in {
        'devices': 'id,device_id,stream_mode,password,channels,name',
        'channels': 'id,did,device_id,channel_id,type,app,stream,name',
        'recordings': 'id,cid,path,size,object_count,started_at,ended_at',
        'media_servers': 'id,secret,ip,hook_ip,sdp_ip',
        'events': 'id,cid,did,image_path', 'unique_ids': 'id',
    }.items():
        query = f'select {fields} from {table} order by id'
        a, b = rows(old, query), rows(new, query)
        require(set(a) <= set(b) if table == 'unique_ids' else a == b, table + ' 主键或属性差异')
        print(table, len(a), len(b))
    for table, field in [('channels', 'config'), ('channels', 'ext'), ('devices', 'ext')]:
        def values(db):
            return {k: json.loads(v or '{}') for k, v in db.execute(f'select id,{field} from {table}')}
        a, b = values(old), values(new)
        if table == 'devices':
            for key, in old.execute("select id from devices where lower(transport) in ('tcp','tls')"):
                # 原 TCP 连接不可恢复，等待设备重新注册。只允许绑定关闭和新增零值。
                if b[key].get('gb_registration_closed') is True and 'gb_registration_closed' not in a[key]:
                    b[key].pop('gb_registration_closed')
                if b[key].get('analysis_interval') == 0 and 'analysis_interval' not in a[key]:
                    b[key].pop('analysis_interval')
        require(a == b, table + '.' + field)
    require(not rows(new, "select id from devices where type is not 'GB28181'"), '设备类型')
    require(not rows(new, 'select c.id from channels c left join devices d on d.id=c.did where c.device_id is not d.device_id or d.id is null'), '通道关联')
    a, b = read_config(src), read_config(dst)
    for section, keys in [('Sip', ['ID', 'Domain', 'Port', 'Password']), ('Media', ['Secret', 'IP', 'SDPIP', 'WebHookIP', 'HTTPPort']), ('Server', ['RTMPSecret', 'Username'])]:
        for key in keys:
            require(a[section][key] == b[section][key], section + '.' + key)
    require(a['Server']['HTTP']['JwtSecret'] == b['Server']['HTTP']['JwtSecret'], 'JWT')
    require(b['Server']['AI']['Disabled'] and b['Server']['Recording']['Disabled'] and not b['Server']['HTTP']['PProf']['Enabled'], '运行开关')
    for image in (src/'cover').iterdir():
        require(image.read_bytes() == (dst/'cover'/image.name).read_bytes(), '封面内容')
    print('covers', len(list((src/'cover').iterdir())), 'OK')


def prepare(old, new, dst):
    require(rows(old, 'select version from versions') == [('0.0.23',)], '源版本')
    check = """select id,device_id from devices d where type='' and substr(id,1,2)='gb'
        and length(device_id)=20 and device_id not glob '*[^0-9]*'
        and exists(select 1 from channels c where c.did=d.id)
        and not exists(select 1 from channels c where c.did=d.id and
        (c.type is not 'GB28181' or c.device_id is not d.device_id)) order by id"""
    all_keys = 'select id,device_id from devices order by id'
    expected = rows(old, check)
    require(expected and expected == rows(old, all_keys), '源设备类型存在歧义')
    with new:
        new.execute('begin immediate')
        require(rows(new, all_keys) == expected, '副本设备集合')
        pending = rows(new, check)
        require(pending == expected or not pending, '候选设备集合')
        result = new.execute("update devices set type='GB28181' where id in (select id from (" + check + '))')
        require(result.rowcount == len(pending) and not rows(new, "select id from devices where type is not 'GB28181'"), '事务行数')
        print('normalized', result.rowcount)
    if 'LegacyAPI' not in read_config(dst):
        config = dst/'config.toml'
        data = re.sub(r'(?m)^(\s*\[Server\.HTTP\.PProf\]\s*(?:#[^\n]*\s*)*Enabled\s*=\s*)true', r'\g<1>false', config.read_text())
        data = data.replace('[Media]', "[Media]\nGBSnapshotFFmpegMode = 'single_frame'\nGBSnapshotImmediateDispatch = true", 1)
        require(not tomllib.loads(data)['Server']['HTTP']['PProf']['Enabled'], '调试开关')
        config.write_text(data + '''
[LegacyAPI]
Enabled = true
WebRedirects = true
SessionBridge = false
FixedMedia = false
EventRead = false
PublicURL = 'http://121.37.88.13:15123'
RTCPort = 8000
RTPRange = '20000-20100'
PublicRTSP = 1554
PublicRTMP = 11935
''')
        ini = dst/'zlm.ini'
        ini.write_text(re.sub(r'(?mi)^apiDebug=.*$', 'apiDebug=0', ini.read_text()))
        ini.chmod(0o600)
        (dst/'maintenance.lock').touch(mode=0o600)


def bridge(dst, cutoff):
    config = dst/'config.toml'
    conf = read_config(dst)
    s = conf['Server']
    require(s['PasswordHash'] and not s['Password'] and not (dst/'admin-credentials.toml').exists(), '凭据状态')
    data = ('owl-admin-session\0' + s['Username'] + '\0' + s['PasswordHash']).encode()
    version = base64.urlsafe_b64encode(hmac.digest(s['HTTP']['JwtSecret'].encode(), data, hashlib.sha256)).decode().rstrip('=')
    text = config.read_text()
    require(not conf['LegacyAPI']['SessionBridge'] and int(cutoff) > 0, '重复启用过渡')
    for key, value in [('SessionBridge','true'), ('InitialVersion',repr(version)), ('CutoverUnix',str(int(cutoff)))]:
        text, count = re.subn(r'(?m)^(\s*' + key + r'\s*=\s*).*$', r'\g<1>' + value, text)
        require(count == 1, key)
    require(tomllib.loads(text)['LegacyAPI']['InitialVersion'] == version, '过渡配置')
    config.write_text(text)


if __name__ == '__main__':
    os.umask(0o077)
    mode, src, dst, *args = sys.argv[1:]
    src, dst = Path(src), Path(dst)
    require(src.resolve() == src and src.parent.parent == ROOT/'backups' and src.name == 'data', '源目录')
    require(dst.resolve() == dst and dst.parent.parent in (ROOT/'instances',ROOT/'rehearsal') and dst.name == 'data', '目标目录')
    for f in dst.rglob('*'):
        require(not f.is_symlink() and (not f.is_file() or f.stat().st_nlink == 1), '副本链接')
    for name in ('data.db','config.toml','zlm.ini'):
        require(not (dst/name).samefile(src/name) and not (dst/name).samefile('/www/gowvp/data/'+name), '源文件重用')
    old = sqlite3.connect((src/'data.db').as_uri()+'?mode=ro', uri=True)
    new = sqlite3.connect((dst/'data.db').as_uri()+'?mode='+('rw' if mode == 'prepare' else 'ro'), uri=True)
    integrity(old)
    integrity(new)
    if mode == 'prepare':
        prepare(old,new,dst)
    elif mode == 'verify':
        verify(old,new,src,dst)
    elif mode == 'bridge':
        bridge(dst,args[0])
    else:
        raise SystemExit('未知操作')
