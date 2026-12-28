#!/usr/bin/env python3
"""Run a real installed agent against disposable Trace fixtures.

Uses existing provider authentication without copying credentials or changing
user-level hooks. Never bypasses hook trust or agent permission checks. The
receipt records versions and capture assertions, never prompts or responses.
"""
import argparse
import hashlib
import json
import os
import pathlib
import platform
import pty
import select
import shutil
import signal
import sqlite3
import subprocess
import tempfile
import time

parser=argparse.ArgumentParser()
# Each agent runs headless with its own normal permission model; nothing here
# skips permission checks. Edits are approved only inside the fixture.
AGENTS={
 'claude-code':{'binary':'claude','mode':'hooks'},
 'codex':{'binary':'codex','mode':'rollout'},
 'factory':{'binary':'droid','mode':'hooks'},
 'opencode':{'binary':'opencode','mode':'database'},
 'agy':{'binary':'agy','mode':'hooks, interactive'},
}
parser.add_argument('--agent',choices=sorted(AGENTS),required=True)
parser.add_argument('--timeout',type=int,default=180,help='seconds the agent may run')
parser.add_argument('--model',help='model for factory, opencode or agy; defaults to the agent\'s own default')
parser.add_argument('--trace',required=True)
parser.add_argument('--receipt',required=True)
parser.add_argument('--manifest',help='stack.json from the same verified archive as the Trace binary')
args=parser.parse_args()
binary=pathlib.Path(args.trace).resolve()
agent=AGENTS[args.agent]['binary']
version=subprocess.check_output([agent,'--version'],text=True,stderr=subprocess.DEVNULL).strip()
started=time.time()
receipt={'agent':args.agent,'agent_version':version,'capture_mode':AGENTS[args.agent]['mode'],'status':'unverified','checks':{},'started_at':int(started*1000),
 'os':{'Linux':'linux','Darwin':'macos'}.get(platform.system(),platform.system().lower()),'arch':platform.machine()}
receipt['trace_binary_sha256']=hashlib.sha256(binary.read_bytes()).hexdigest()
if args.manifest:
 manifest=json.loads(pathlib.Path(args.manifest).read_text())
 receipt['stack_version']=manifest['version']
 receipt['sources']={name:source['commit'] for name,source in manifest['sources'].items()}


def agy_requires_login(cwd, env):
 # Older clients may not support --status. An unknown result must still
 # reach the interactive runner. Never copy status output into the receipt.
 try:
  result=subprocess.run([agent,'login','--status'],cwd=cwd,env=env,stdin=subprocess.DEVNULL,
                        stdout=subprocess.PIPE,stderr=subprocess.STDOUT,timeout=min(args.timeout,15))
 except subprocess.TimeoutExpired:
  return False
 return result.returncode!=0 and any(text in result.stdout.lower() for text in
                                      (b'not signed in',b'not logged in',b'not authenticated'))


with tempfile.TemporaryDirectory(prefix='trace-live-') as directory:
 root=pathlib.Path(directory)/'repo';root.mkdir()
 tools=pathlib.Path(directory)/'bin';tools.mkdir();shutil.copy2(binary,tools/'trace')
 env=dict(os.environ,PATH=str(tools)+os.pathsep+os.environ['PATH'],TRACE_COMPANIONS='0',TRACE_HOME=str(pathlib.Path(directory)/'trace-user'))
 # Owner-only Vaultly privileges must never be inherited by an agent run.
 env.pop('VAULTLY_HUMAN_MODE',None)
 subprocess.run(['git','init','-q',str(root)],check=True)
 (root/'acceptance.txt').write_text('before\n')
 subprocess.run([str(binary),'--repo',str(root),'init','--agent',args.agent],env=env,check=True,stdout=subprocess.DEVNULL)
 prompt='This is an isolated Trace acceptance fixture. Change only acceptance.txt to exactly "trace acceptance passed" followed by a newline. Do not commit, run shell commands, access the network, inspect credentials, or change any other file. Then reply done.'
 # The default Codex adapter follows the normal on-disk rollout. Ephemeral
 # sessions deliberately omit that file and cannot verify this capture mode.
 command={
  'claude-code':[agent,'-p','--permission-mode','acceptEdits','--max-budget-usd','1','--settings',str(root/'.claude/settings.local.json'),'--output-format','json',prompt],
  'codex':[agent,'exec','--json','--sandbox','workspace-write',prompt],
  # --auto low permits file edits only; no cloud sync of the fixture session.
  'factory':[agent,'exec','--auto','low','--no-cloud-sync','--cwd',str(root),prompt],
  # --auto approves only permissions that are not explicitly denied.
  'opencode':[agent,'run','--auto','--archived',prompt],
  # agy -p exits before its final PostInvocation and Stop hooks (1.5.26), so
  # agy runs interactively in a pseudo-terminal. Folder trust for this fixture
  # alone is passed as session-only settings, which agy never saves.
  'agy':[agent,'--mode','accept-edits','--settings',json.dumps({'trustedWorkspaces':[str(root)]}),'-i',prompt],
 }[args.agent]
 if args.model:
  if args.agent not in ('factory','opencode','agy'):parser.error('--model applies to factory, opencode and agy')
  # Options follow the subcommand (droid exec, opencode run); agy has none.
  at=1 if args.agent=='agy' else 2
  command[at:at]=['--model' if args.agent=='agy' else '-m',args.model]
 def recorded():
  try:
   with sqlite3.connect(root/'.trace/trace.db') as db:
    return (db.execute('SELECT count(*) FROM turns WHERE ended_at IS NOT NULL').fetchone()[0],
            db.execute('SELECT count(*) FROM keyframes WHERE seq>0').fetchone()[0])
  except sqlite3.Error:return (0,0)
 def interactive(command):
  # Declines every command prompt; never answers a trust prompt; quits with
  # /exit once Trace has recorded the completed turn.
  pid,fd=pty.fork()
  if pid==0:
   os.chdir(root);os.execvpe(command[0],command,dict(env,TERM='xterm-256color'))
  screen=b'';declined=0;deadline=time.monotonic()+args.timeout;finished=False
  try:
   while time.monotonic()<deadline:
    ready,_,_=select.select([fd],[],[],0.5)
    if ready:
     try:chunk=os.read(fd,65536)
     except OSError:break
     if not chunk:break
     screen=(screen+chunk)[-65536:]
     if b'trust this folder' in screen:
      receipt['reason']='workspace_trust_prompt';break
     if b'Run this command?' in screen:
      screen=b'';declined+=1;time.sleep(.5);os.write(fd,b'4');time.sleep(.3);os.write(fd,b'\r')
    if not finished and all(recorded()):
     finished=True;time.sleep(1);os.write(fd,b'/exit\r')
   if not finished:receipt.setdefault('reason','turn_not_recorded_before_timeout')
   receipt['checks']['agent_exited_successfully']=False
   end=time.monotonic()+15
   while time.monotonic()<end:
    done,status=os.waitpid(pid,os.WNOHANG)
    if done:
     receipt['checks']['agent_exited_successfully']=finished and os.waitstatus_to_exitcode(status)==0;pid=0;break
    if select.select([fd],[],[],.2)[0]:
     try:os.read(fd,65536)
     except OSError:pass
  finally:
   if pid:
    os.kill(pid,signal.SIGKILL);os.waitpid(pid,0)
   os.close(fd)
  receipt['commands_declined']=declined
 process=None
 try:
  if args.agent=='codex':
   # Initial baseline scanning must finish before this fixture creates a new
   # rollout, otherwise it can be mistaken for pre-existing session history.
   ready=root/'.trace/codex-offsets.json'
   startup_deadline=time.monotonic()+30
   while not ready.is_file() and time.monotonic()<startup_deadline:time.sleep(.1)
   receipt['checks']['adapter_started']=ready.is_file()
   if not ready.is_file():raise subprocess.TimeoutExpired('Codex capture adapter startup',30)
  if args.agent=='agy':
   if agy_requires_login(root,env):
    receipt['reason']='login_required'
    receipt['checks']['agent_exited_successfully']=False
   else:
    interactive(command)
  else:
   # Droid may use more than one authentication method. Try the real edit,
   # then classify only a confirmed login error. Discard all diagnostics.
   diagnostic=subprocess.PIPE if args.agent=='factory' else subprocess.DEVNULL
   process=subprocess.Popen(command,cwd=root,env=env,stdin=subprocess.DEVNULL,stdout=subprocess.DEVNULL,stderr=diagnostic,start_new_session=True)
   _,message=process.communicate(timeout=args.timeout)
   if process.returncode and message and any(text in message.lower() for text in
                                            (b'please log in',b'not logged in',b'login required',b'please login')):
    receipt['reason']='login_required'
   del message
   receipt['checks']['agent_exited_successfully']=process.returncode==0
  target=root/'acceptance.txt'
  receipt['checks']['expected_file_bytes']=not target.is_symlink() and target.is_file() and target.read_bytes()==b'trace acceptance passed\n'
  deadline=time.time()+5
  while time.time()<deadline:
   with sqlite3.connect(root/'.trace/trace.db') as db:
    turns=db.execute('SELECT count(*) FROM turns WHERE ended_at IS NOT NULL').fetchone()[0]
    frames=db.execute('SELECT count(*) FROM keyframes WHERE seq>0').fetchone()[0]
   if turns and frames or receipt.get('reason')=='login_required':break
   time.sleep(.1)
  receipt['checks']['completed_turn_recorded']=turns>0
  receipt['checks']['keyframe_recorded']=frames>0
  receipt['status']='passed' if all(receipt['checks'].values()) else 'failed'
  if receipt.get('reason')=='login_required':receipt['status']='blocked'
 except subprocess.TimeoutExpired:
  receipt['status']='blocked';receipt['reason']='agent_timeout_or_authentication_unavailable'
 finally:
  if process and process.poll() is None:
   os.killpg(process.pid,signal.SIGTERM)
   try:process.wait(timeout=5)
   except subprocess.TimeoutExpired:os.killpg(process.pid,signal.SIGKILL);process.wait()
  pidfile=root/'.trace/daemon.pid'
  # Only this fixture's own child daemon may be stopped. Its PID was written
  # into the directory created above; no user's project daemon is targeted.
  if pidfile.exists():
   try:os.kill(int(pidfile.read_text()),signal.SIGTERM)
   except ProcessLookupError:pass
receipt['finished_at']=int(time.time()*1000)
path=pathlib.Path(args.receipt);path.parent.mkdir(parents=True,exist_ok=True)
fd=os.open(path,os.O_WRONLY|os.O_CREAT|os.O_TRUNC,0o600)
with os.fdopen(fd,'w') as file:json.dump(receipt,file,indent=2);file.write('\n')
print(json.dumps(receipt))
raise SystemExit(0 if receipt['status']=='passed' else 1)
