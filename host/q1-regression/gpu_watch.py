"""Capture only event categories and test-process IDs in disposable Q1 boots."""
import re
import secrets
import subprocess
import threading
from contextlib import contextmanager

EVENTS = {
    'exit': r'GPU process exited unexpectedly',
    'reinit': r'Reinitialized the GPU process after a crash',
    'invalid': r'GPU state invalid after',
    'deviceLost': r'VK_ERROR_DEVICE_LOST',
    'childDied': (r'^\s*\d+\.\d+\s+(?:\S+\s+)?\d+\s+\d+\s+[A-Z]\s+am_(?:proc_died|crash)\s*:\s*'
                  r'\[\s*\d+\s*,\s*\d+\s*,\s*com\.android\.chrome:privileged_process\d*(?=,|\])'),
}


def events(log):
    rows = []
    for line in log.splitlines():
        for kind, pattern in EVENTS.items():
            if re.search(pattern, line, re.I):
                stamp = re.match(r'\s*(\d+\.\d+)', line)
                code = re.search(r'exit_code=(-?\d+)', line)
                origin = re.match(r'\s*\d+\.\d+\s+(?:(?:\S+)\s+)?(\d+)\s+\d+\s+[A-Z]\s+([^:\s]+)',line)
                pid = origin[1] if origin else None
                chrome = kind == 'childDied'
                rows.append(dict(kind=kind, epoch=stamp[1] if stamp else None, pid=pid,
                                 source='chrome' if chrome else ('unmatched' if pid else 'unknown'),
                                 code=int(code[1]) if code else None))
                break
    return rows


class Stream:
    def __init__(self,execute):
        self.execute=execute
        self.marker='q1gpu'+secrets.token_hex(8)
        self.seen=threading.Event()
        self.rows=[]
        self.started=False
        self.pending=''

    def consume(self,lines):
        for line in lines:
            if self.marker in line:
                self.started=True
                if self.pending and self.pending in line:self.seen.set()
            elif self.started and any(x in line.lower() for x in
                    ('gpu process','gpu state','vk_error_device_lost','privileged_process')):
                self.rows.extend(events(line))

    def barrier(self,phase):
        self.pending=self.marker+'-'+phase
        self.seen.clear()
        self.execute('log','-t','Q1Probe',self.pending)
        return self.seen.wait(6)


@contextmanager
def stream(ident,execute,clean):
    if not re.fullmatch('[0-9a-f]{12}',ident):
        raise ValueError('invalid test instance')
    obj=Stream(execute)
    # Drain continuously. On fresh Play profiles the 256 KiB main buffer can
    # wrap before even the first screenshot. Do not retain full log lines.
    with subprocess.Popen(['docker','exec','-t','pp-'+ident,'logcat','-b','main','-b','events',
                           '-v','epoch'],env=clean,stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL,text=True,errors='replace') as proc:
        reader=threading.Thread(target=obj.consume,args=(proc.stdout,),daemon=True)
        reader.start()
        try:
            if not obj.barrier('begin'):
                raise RuntimeError('GPU 日志起始标记缺失')
            yield obj
        finally:
            proc.terminate()
            try:proc.wait(3)
            except subprocess.TimeoutExpired:proc.kill()
            reader.join(3)


def checkpoint(frame, phase, command, monitor):
    watch = frame.setdefault('gpuWatch', dict(samples=[], events=[]))
    raw = command('sh','-c',r"""
ps -A -o PID,ARGS | grep 'com.android.chrome' | grep -v grep
echo Q1_END""", timeout=20)
    pids = sorted(set(re.findall(r'^\s*(\d+)\s+com\.android\.chrome:privileged_process', raw, re.M)))
    seen = monitor.barrier(phase) and 'Q1_END' in raw
    chrome = sorted(set(re.findall(r'^\s*(\d+)\s+com\.android\.chrome(?=[:\s]|$)', raw, re.M)))
    sample = dict(phase=phase, covered=seen, privileged=pids, chrome=chrome)
    watch['samples'].append(sample)
    known = {p for s in watch['samples'] for p in s['chrome']}
    watch['events'],watch['unattributed']=[],[]
    for event in monitor.rows.copy():
        if event['source']=='chrome' or event['pid'] in known:
            watch['events'].append(dict(event,source='chrome'))
        else:
            watch['unattributed'].append(event)
    if watch['events'] and 'exitReasons' not in watch:
        info = command('dumpsys','activity','exit-info','com.android.chrome',timeout=10)
        watch['exitReasons'] = []
        for block in info.split('ApplicationExitInfo #')[1:]:
            if 'com.android.chrome:privileged_process' in block:
                watch['exitReasons'].append(dict(re.findall(r'\b(pid|reason|subreason|status|timestamp)=([0-9:.\-]+)',block)))


def healthy(frame,phases=('local','webgl','webgl2','canvas')):
    w = frame['gpuWatch']
    samples = w['samples']
    return (not w['events'] and [s['phase'] for s in samples] == list(phases)
            and all(s['covered'] and s['privileged'] and
                    s['privileged'] == samples[0]['privileged'] for s in samples))


def matrix_ok(frame):
    rows = frame['browser']['presentation']
    expected = {(kind, size, aa, keep) for kind in ('webgl','webgl2')
                for size in (128,640) for aa in (False,True) for keep in (False,True)}
    return (len(rows) == len(expected) and
            {(x['kind'],x['width'],x['aa'],x['keep']) for x in rows if x.get('ok') is True} == expected)
