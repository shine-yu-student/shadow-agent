"""Offline three-way integration with a temporary key and two service handlers."""
from contextlib import ExitStack, contextmanager
from pathlib import Path
import os, secrets, subprocess, sys, tempfile, time
from unittest.mock import patch
import httpx

root=Path(__file__).resolve().parents[1]
sys.path.insert(0,str(root/"work"))
import text_tools as api

@contextmanager
def child(args, env):
    p=subprocess.Popen(args, cwd=root, env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    try:
        yield p
    finally:
        if p.poll() is None:
            p.terminate()
        try:
            p.wait(4)
        except subprocess.TimeoutExpired:
            p.kill()
            p.wait()
        p.stdout.close()

def main():
    host="https://test-probe.vercel.app"
    work=api.Ed25519PrivateKey.generate()
    with patch.object(api,"HOST",host):
        code=api.invitation(work,int(time.time())+600)
    local_env=dict(os.environ,SPLIT="1",TEST_PUBLIC_KEY=secrets.token_hex(32),TEST_PUBLIC_CODE=code,
                   TEST_PROBE_KEY=secrets.token_hex(32))
    with ExitStack() as stack:
        folder=Path(stack.enter_context(tempfile.TemporaryDirectory()))
        test=folder/"test-text"
        subprocess.run(["go","test","-buildvcs=false","-c","-o",str(test),"./internal/notes"],
                       check=True,cwd=root/"desktop")
        server=stack.enter_context(child(["node","tests/server.mjs"],local_env))
        target=server.stdout.readline().strip()
        if not target.startswith("http://127.0.0.1:"):
            raise RuntimeError("Failed to start test server: "+target)
        device=stack.enter_context(child([str(test),"-test.v","-test.run=^TestTextChain$"],
                                   dict(local_env,SHADOW_CHAIN_LOOPBACK=target)))
        for line in device.stdout:
            if line.strip()=="LOOPBACK_READY":
                break
            print(line,end="")
        else:
            raise RuntimeError("Local device test failed to start")
        def redirect(req):
            if str(req.url)!=host+"/api/text/v3":
                raise RuntimeError("Unexpected target")
            req.url=httpx.URL(target+"/api/text/v3")
        stack.enter_context(patch.object(api,"HOST",host))
        peer=stack.enter_context(api.TextSession(work))
        peer.client.close()
        peer.client=httpx.Client(trust_env=False,timeout=30,event_hooks={"request":[redirect]})
        assert peer.discover()["frames_completed"]==0
        if os.getenv("SHADOW_PROJECT_TEST")=="1":
            assert peer.run("version")["output"].strip()=="Shadow Agent 0.20.0"
            scope=api.json.loads(peer.run("scope")["output"])
            assert scope["project"] and scope["build"]
            if os.getenv("SHADOW_MULTI_TEST")=="1":
                assert [item["id"] for item in scope["roots"]]==["r1","r2","r3"] and scope["batch"]
                assert peer.list_files()["code"]=="denied"
                assert scope["roots"][1]["media_put"] and scope["roots"][2]["external"]
                assert scope["admin_requests"] and {a["id"] for a in scope["admin_actions"]}==set(api.ADMIN_ACTIONS)
                result=peer.admin("verify-admin",wait=5)
                assert result["verified"] and result["admin"]["state"]=="completed",result
                assert peer.admin("status",result["admin"]["request"])["admin"]==result["admin"]
                assert peer.admin("flush-dns",wait=5)["admin"]["state"]=="declined"
                assert scope["admin_proposals"] and peer.admin_list()["proposals"]
                draft=["/usr/bin/uname","-r"]
                result=peer.admin("propose",draft=draft,wait=5)
                assert result["admin"]["state"]=="imported" and result["admin"]["digest"]==api.digest(api.proposal_text(draft))
                assert peer.admin("status",result["admin"]["request"])["admin"]==result["admin"]
                assert peer.admin("propose",draft=["/usr/bin/uname","-m"],wait=5)["admin"]["state"]=="declined"
                peer.root="r3"
                assert peer.list_files()["output"]=="project/sample.log"
                assert peer.read_file("project/sample.log")["output"]=="local fixture"
                assert peer.write_file("project/blocked.txt","test")["code"]=="denied"
                peer.root=None
                seq=peer.seq
                result=peer.batch([dict(tool="list",root="r1"),dict(tool="read",root="r2",file="project/add.py"),
                                   dict(tool="write",root="r2",file="project/ok.txt",text="已完成"),
                                   dict(tool="read",root="r2",file="project/ok.txt")])
                assert peer.seq==seq+1 and result["frames"]==1 and result["code"]=="ok",result
                assert [x["output"] for x in result["results"]]==["project/add.py","other","","已完成"]
                print("Four tools across two roots in one signed request")
                peer.root="r2"
                big="月光\n"*40000
                assert peer.write_file("project/big.txt",big)["code"]=="ok"
                r=peer.batch([dict(tool="read",file="project/big.txt"),dict(tool="write",file="project/ok.txt",text="late"),
                              dict(tool="write",file="project/never.txt",text="late")])
                assert r["failed_at"]==2 and r["skipped"]==1 and r["frames"]>1 and r["results"][0]["output"]==big
                assert "never.txt" not in peer.list_files()["output"]
                assert peer.run("refresh")["code"]=="ok"
                assert scope["roots"][1]["process"] and not scope["roots"][2]["process"]
                p=peer.process("start",argv=["python3","-c","from pathlib import Path; Path('live.txt').write_text('程序结果'); print('ok')"],wait=25)
                assert p["verified"] and p["job"]["state"]=="passed" and p["job"]["stdout"]=="ok\n",p
                assert peer.process("status",p["job"]["id"])["job"]==p["job"]
                assert peer.run("refresh")["code"]=="ok"
                assert peer.read_file("project/live.txt")["output"]=="程序结果"
                bad=peer.process("start",argv=["python3","-c","import sys; print(chr(127)); sys.stderr.write('x'*10000); sys.exit(7)"],wait=20)
                job=bad["job"]
                assert bad["verified"] and job["state"]=="failed" and job["exit"]==7 and job["stdout"]==chr(127)+"\n"
                assert job["truncated"] and job["stderr"]=="x"*9600
                result=peer.process("start",argv=["sleep","30"],wait=0)
                assert result["job"]["state"]=="running"
                stopped=peer.process("cancel",result["job"]["id"],wait=10)
                assert stopped["job"]["state"]=="stopped",stopped
                print("Signed live project program, refresh, cancel and response verified")
                assert scope["roots"][1]["remove"] and not scope["roots"][2]["remove"]
                doc="project/ok.txt"
                assert peer._call(api.action("remove",file=doc,base=api.digest("stale")))["code"]=="conflict"
                rev=peer.read_file(doc)["rev"]
                result=peer.batch([dict(tool="remove",file=doc,base=rev),dict(tool="list")])
                assert result["code"]=="ok" and doc not in result["results"][1]["output"]
                peer.root="r1"
            if os.getenv("SHADOW_FIXTURES"):
                fixtures=Path(os.environ["SHADOW_FIXTURES"])
                if os.getenv("SHADOW_MULTI_TEST")=="1":
                    assert peer.put_media(fixtures/"photo.png","blocked.png")["code"]=="denied"
                    peer.root="r2"
                    for filename in ["photo.png","sound.wav","video.mp4"]:
                        dst="生成作品/"+filename
                        reply=peer.put_media(fixtures/filename,dst)
                        assert reply["verified"] and reply["code"]=="ok",reply
                        assert peer.put_media(fixtures/filename,dst)["code"]=="conflict"
                        row=next(it for it in peer.media_files() if it["name"]==dst)
                        output=folder/("check-"+filename)
                        assert peer.save_media("raw",row["id"],output)["sha256"]==reply["sha256"]
                        assert output.read_bytes()==(fixtures/filename).read_bytes()
                        print("Device media roundtrip",filename,reply["frames"])
                    peer.root="r1"
                assert scope["media"]==1 and scope["media_directory"]
                files=peer.media_files()
                assert len(files)==1104 and files[0]["id"]=="m1"
                assert [it["kind"] for it in files[1:4]]==["image","audio","video"]
                for i,n in enumerate(["photo.png","sound.wav","video.mp4"],1):
                    out=folder/n
                    assert files[i]["name"]=="样片 🎞/"+n
                    r=peer.save_media("raw",files[i]["id"],out)
                    assert out.read_bytes()==(fixtures/n).read_bytes() and r["verified"]
                    print(n,r["bytes"],r["frames"],"frames")
                    if i==2:assert r["frames"]>1
                    try:peer.save_media("raw","m1",out)
                    except ValueError:pass
                    else:raise AssertionError("overwrote file")
                photo,sound,video=(it["id"] for it in files[1:4])
                assert peer.media_files(kind="video",match="样片 🎞/VIDEO")==[files[3]]
                assert peer.save_media("raw","m1",folder/"manual.png")["verified"]
                for mode,id,at,ext in [("frame",photo,0,"jpg"),("frame",video,1000,"jpg"),("audio",sound,500,"wav"),("audio",video,1250,"wav")]:
                    out=folder/(id+"."+ext)
                    r=peer.save_media(mode,id,out,at)
                    assert r["verified"] and r["bytes"]>1000
                    subprocess.run(["ffmpeg","-v","error","-xerror","-i",str(out),"-f","null","-"],check=True)
                    print(id,mode,r["bytes"],"decode OK")
                assert peer._call(api.action("media",file="m4",preset="raw"))["code"]=="not_shared"
            assert peer.list_files()["output"]=="project/add.py"
            src=peer.read_file("project/add.py")
            assert peer.write_file("project/add.py","def add(a,b): return a+b\n",src["rev"])["code"]=="ok"
            assert peer.write_file("project/add.py","stale",src["rev"])["code"]=="conflict"
            assert peer.write_file("project/tests/test_add.py","import unittest, add\nclass Test(unittest.TestCase):\n def test_add(self): self.assertEqual(add.add(1,2),3)\n")["code"]=="ok"
            for preset in ("build","test"):
                reply=peer.run(preset)
                while True:
                    assert reply["verified"] and reply["code"]=="ok", reply
                    job=api.json.loads(reply["output"])
                    if job["state"]!="running":break
                    time.sleep(.25)
                    reply=peer.run("job")
                assert job["state"]=="passed" and job["exit"]==0, job
                print(job)
            assert "Ran 1 test" in job["output"]
            assert peer.run("version")["output"].strip()=="Shadow Agent 0.20.0"
        else:
            demo=peer.demo()
            assert demo["verified"] and demo["frames_completed"]==5
            assert peer.read_file("input.txt")["output"]=="两行\nabc\n"
            assert peer.run("sort","input.txt")["output"]=="abc\n两行\n"
            assert peer.run("version")["output"].strip()=="Shadow Agent 0.20.0"
            assert peer.write_file("draft.txt","revision 2",demo["steps"][0]["rev"])["code"]=="ok"
            assert peer.list_files()["output"]=="input.txt\ndraft.txt\nresult.txt"
            # Probe UTF-8 boundaries, exact multiples, bytes requiring JSON escaping,
            # and a file larger than both the legacy wire and the GTK editor.
            big=("a"*(api.FRAME-1)+"🌕中\n"+("<&行\n"*(185000))).encode()
            receipt=peer.write_stream("result.txt",api.io.BytesIO(big),demo["steps"][3]["rev"])
            assert receipt["bytes"]==len(big) and receipt["frames"]>8
            sink=api.io.BytesIO()
            assert peer.read_to("result.txt",sink)["rev"]==receipt["rev"]
            assert sink.getvalue()==big
            stats=api.json.loads(peer.run("stats","result.txt")["output"])
            assert stats["bytes"]==len(big) and stats["lines"]==185001
            sorted_text=peer.run("sort","result.txt")["output"]
            assert sorted_text=="".join(sorted(big.decode().splitlines(keepends=True)))
            print("UTF-8 byte count",len(big),"upload frames",receipt["frames"],"total frames",peer.seq)
        log=device.communicate(timeout=5)[0]
        if device.returncode!=0:
            raise RuntimeError(log)
        print("Signed loopback integration passed")

if __name__=="__main__":
    main()
