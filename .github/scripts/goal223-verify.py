import hashlib,json,os,pathlib,re,subprocess,sys
root=pathlib.Path(os.environ['GITHUB_WORKSPACE'])
spec=json.loads((root/'.github/goal223-source.json').read_text())
evidence=pathlib.Path(os.environ['RUNNER_TEMP'])/'goal223-evidence'
evidence.mkdir(exist_ok=True)
def git(*args): return subprocess.check_output(['git',*args],cwd=root,text=True).strip()
mode=sys.argv[1]
if mode in ('identity','verify-source'):
    assert os.environ['GITHUB_REPOSITORY']==spec['repository']
    assert os.environ['GITHUB_EVENT_NAME']=='push'
    assert os.environ['GITHUB_REF']=='refs/heads/'+spec['branch']
    assert 'full-ci' not in os.environ['GITHUB_REF']
    if mode=='identity':
        assert git('rev-parse','HEAD^{tree}')==os.environ['GOAL223_EXPECTED_TREE']
    assert os.environ['GITHUB_RUN_ATTEMPT']=='1'
    assert git('rev-parse','HEAD')==os.environ['GITHUB_SHA']
    assert git('rev-parse','HEAD^')==spec['base']
    if mode=='identity':
        assert os.environ['GOAL223_EXPECTED_HEAD']==git('rev-parse','HEAD')
    print('verified_source_preflight=true')
    changed=git('diff','--name-only',spec['base'],'HEAD').splitlines()
    assert sorted(changed)==spec['expected_changed_paths'],changed
    for name,digest in spec['source_files'].items():
        assert hashlib.sha256((root/name).read_bytes()).hexdigest()==digest,name
    for key in ('OPENAI_API_KEY','CODEX_API_KEY','KIMI_API_KEY'):
        assert not os.environ.get(key),key+' must be empty'
    record={'repository':spec['repository'],'head':git('rev-parse','HEAD'),'tree':git('rev-parse','HEAD^{tree}'),'base':spec['base'],'workflow_sha256':hashlib.sha256((root/'.github/workflows/goal223-adapter-qualification.yml').read_bytes()).hexdigest(),'source_files':spec['source_files'],'changed_paths':changed,'run_id':os.environ['GITHUB_RUN_ID'],'attempt':os.environ['GITHUB_RUN_ATTEMPT']}
    print('parent_sha='+git('rev-parse','HEAD^'))
    print('workflow_sha256='+record['workflow_sha256'])
    (evidence/'identity.json').write_text(json.dumps(record,indent=2)+'\n')
    print(json.dumps(record,sort_keys=True))
elif mode=='go-tests':
    events=[json.loads(s) for s in pathlib.Path(sys.argv[2]).read_text().splitlines() if s.startswith('{')]
    failures=[e for e in events if e.get('Action')=='fail']
    assert not failures,failures
    assert events and all(e.get('Action') in {'start','run','output','pass','bench','skip','fail','pause','cont'} for e in events)
    passes=[e['Test'] for e in events if e.get('Action')=='pass' and 'Test' in e and '/' not in e['Test']]
    assert len(passes)==len(spec['required_tests']) and set(passes)==set(spec['required_tests']),passes
    skipped=[e for e in events if e.get('Action')=='skip' and e.get('Test') in spec['required_tests']]
    assert not skipped,skipped
    (evidence/'required-tests.json').write_text(json.dumps({'passed':len(passes),'names':sorted(passes),'failures':0,'skipped':0},indent=2)+'\n')
    print('verified_required_tests='+str(len(passes)))
elif mode=='rust-tests':
    text=pathlib.Path(sys.argv[2]).read_text()
    names=re.findall(r'^test (.+) \.\.\. ok$',text,re.M)
    summaries=re.findall(r'^test result: ok\. (\d+) passed; (\d+) failed; (\d+) ignored;',text,re.M)
    assert summaries==[(str(len(spec['required_tests'])),'0','0')],summaries
    assert len(names)==len(spec['required_tests']) and set(names)==set(spec['required_tests']),names
    (evidence/'required-tests.json').write_text(json.dumps({'passed':len(names),'names':sorted(names),'failures':0,'ignored':0},indent=2)+'\n')
    print('verified_required_tests='+str(len(names)))
else: raise SystemExit('unknown verification mode')
