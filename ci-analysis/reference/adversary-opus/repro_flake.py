# Which failed main push runs would turn green if the 3 flake-fix PRs (#33050 #33055 #32607) merged?
import json,collections
DD='/home/coder/.xum/sessions/8608ebfaee/scratch/interrogate/data/'
R={str(json.loads(l)['id']):json.loads(l) for l in open(DD+'runs.jsonl')}
J=collections.defaultdict(list)
for l in open(DD+'alljobs.jsonl'):
    j=json.loads(l); J[str(j['run'])].append(j)
# failing Go test per run, read from the failed-job logs (gh run view --log-failed)
GO={'47394660079':'TestAgentConnBoundsResponseBodies','47654564903':'TestCopilot_CreateInterceptor+TestTemplatePush',
    '47848303996':'TestDynamicParameterBuild','47856191258':'TestChatProjectPinsConcurrentWrites+TestAgentConnBoundsResponseBodies',
    '47860270652':'TestDynamicParameterBuild','47864216337':'TestChatProjectPinsConcurrentWrites','47868735607':'TestDynamicParameterBuild'}
FIXED={'TestAgentConnBoundsResponseBodies','TestDynamicParameterBuild','TestChatProjectPinsConcurrentWrites'}
main=[r for r in R.values() if r['event']=='push' and r['head_branch']=='main']
done=[r for r in main if r['conclusion']!='cancelled']; red=[r for r in main if r['conclusion']=='failure']
still=0
for r in red:
    rid=str(r['id']); fj=sorted({j['name'] for j in J[rid] if j['conclusion']=='failure'}-{'required'})
    sb='Storybook' in fj; gofix=rid in GO and set(GO[rid].split('+'))<=FIXED
    green=(not sb) and gofix
    still+= not green
    print(rid, fj, GO.get(rid,'-'), '-> green after fixes' if green else '-> still red')
print('main runs %d, non-cancelled %d, red %d = %.0f%% of non-cancelled, %.0f%% of all'%(len(main),len(done),len(red),100*len(red)/len(done),100*len(red)/len(main)))
print('still red after the 3 fixes: %d = %.0f%% of non-cancelled'%(still,100*still/len(done)))
