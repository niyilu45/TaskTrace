param([string]$OutputDirectory = '.local-build/floating-progress-sync-tests')
$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path $PSScriptRoot -Parent
$testRoot = [IO.Path]::GetFullPath((Join-Path $repoRoot $OutputDirectory))
$expectedRoot = [IO.Path]::GetFullPath((Join-Path $repoRoot '.local-build')).TrimEnd('\') + '\'
if (!$testRoot.StartsWith($expectedRoot, [StringComparison]::OrdinalIgnoreCase)) { throw 'Performance test output must remain inside .local-build.' }
$testRoot = Join-Path $testRoot ([Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $testRoot -Force | Out-Null
# Only pure production readers and an invisible in-memory task surface run. No app startup,
# server, user database, session, watcher, team share or installed process is touched.
$source = @'
using System;
using System.Collections.Generic;
using System.Linq;
internal sealed partial class FloatingWindow {
    static Dictionary<string,object> ProgressTestRecord(long id,string day,string author,string shared,string merged,string team,string created) {
        return new Dictionary<string,object>{{"id",id},{"created",created},{"comment","<h3 data-tasktrace-merged=\""+merged+"\" data-tasktrace-team-merged=\""+team+"\">每日进展 · "+day+"</h3><p>"+shared+"</p>"+(String.IsNullOrEmpty(shared)?"":FloatingTeamMarkerHtml(shared,author))},{"author",new Dictionary<string,object>{{"username",author}}}};
    }
    static void TestParallelParagraphs(string day) {
        const string time="2026-10-13T10:00:00Z";
        string original="<p>Old-A</p><p>Same</p><p>Old-B</p><p>Old-C</p>";
        string expected="<p>New-A</p><p>Same</p><p>New-B</p><p>New-C</p>";
        var old=ProgressTestRecord(8,day,"member","old","","",time);
        var basis=ProgressTestRecord(1,day,"member","base","","old",time);
        basis["comment"]=((string)basis["comment"]).Replace("<p>base</p>",original);
        var rows=new List<Dictionary<string,object>>{basis,old};
        foreach(string key in new[]{"C","A","B"}) {
            var note=ProgressTestRecord(rows.Count,day,"member",key,"","old,base",time);
            note["comment"]=((string)note["comment"]).Replace("<p>"+key+"</p>",original.Replace("Old-"+key,"New-"+key));
            rows.Add(note);
        }
        var primary=(string)rows[2]["comment"];
        foreach(bool reverse in new[]{false,true}) {
            if(reverse)rows.Reverse();
            var merged=DailyHistory(rows).Single();
            if(!(merged is ConcurrentProgress) || ProgressBody((string)merged["comment"])!=expected ||
                ProgressBaseVersion(merged)!=CommentDigest(primary))
                throw new Exception("Parallel edits brought back obsolete paragraphs: "+merged["comment"]);
        }
        string first=original.Replace("Old-A","New-A"),second=original.Replace("Old-A","Other-A");
        string third=original.Replace("Old-C","New-C");
        string edges=first.Replace("Old-C","New-C"),middle=original.Replace("Old-B","New-B");
        if(MergeBranchBodies(new[]{edges,middle},original)!=expected || MergeBranchBodies(new[]{middle,edges},original)!=expected)
            throw new Exception("Changes surrounding an independent edit brought back old paragraphs");
        old["progress_archived"]=true;
        basis["progress_archived"]=true;
        var archived=new List<Dictionary<string,object>>{old,basis};
        if(DailyHistory(archived).Count!=0 || ProgressDates(archived).Count!=0)
            throw new Exception("Deleted progress reappeared in history or on the calendar");
        archived.Add(ProgressTestRecord(12,day,"member","sibling","","base",time));
        if(Convert.ToInt64(DailyHistory(archived).Single()["id"])!=12)
            throw new Exception("An independent branch was archived");
        if(MergeBranchBodies(new[]{first,third,second},original)!=first.Replace("New-A</p>","New-A</p><p>Other-A</p>").Replace("Old-C","New-C"))
            throw new Exception("Overlapping edits dropped a competing paragraph or duplicated an independent change");
        if(MergeBranchBodies(new[]{original.Replace("<p>Old-A</p>",""),third},original)!=third.Replace("<p>Old-A</p>",""))
            throw new Exception("Unrelated edits restored a removed paragraph");
        if(MergeBranchBodies(new[]{original+"<p>added</p>",first},original)!=first+"<p>added</p>")
            throw new Exception("An independent insertion disappeared");
        Console.WriteLine("PASS disjoint daily paragraphs, competing revisions, insertions, removals, primary and previous versions.");
    }
    static void TestAdjacentProgressEdits() {
        string a="<p>A0</p>",b="<p>B0</p>",c="<p>C0</p>",d="<p>D0</p>";
        string a1="<p>A1</p>",b1="<p>B1</p>",a2="<p>A2</p>",b2="<p>B2</p>",c2="<p>C2</p>";
        string original=a+b+c,left=a1+b1+c,right=a2+b+c2;
        if(MergeBranchBodies(new[]{left,right},original)!=a1+a2+b1+c2 ||
            MergeBranchBodies(new[]{right,left},original)!=a2+a1+b1+c2)
            throw new Exception("Adjacent edits restored the old middle paragraph");
        if(MergeBranchBodies(new[]{left,a2+b2+c},original)!=a1+b1+a2+b2+c)
            throw new Exception("Equally wide alternatives were interleaved");
        if(MergeBranchBodies(new[]{c+d,right+d},original+d)!=a2+c2+d)
            throw new Exception("Partially overlapping deletion brought back B0");
        if(MergeBranchBodies(new[]{left,a+d+b+c},original)!=a1+d+b1+c)
            throw new Exception("An insertion inside an independently updated range was misplaced");
        if(MergeBranchBodies(new[]{b+a+c,right},original)!=b+a+a2+b+c2 ||
            MergeBranchBodies(new[]{a1+a1+c,right},original)!=a1+a1+a2+b+c2)
            throw new Exception("Ambiguous moves or repeated replacements were split");
        string pre="<pre>  keep \n\t spaces </pre>",tail="<p></p>"+pre+"<p>  spaced  </p>";
        if(MergeBranchBodies(new[]{" \r\n"+a1+" \r\t\n\f"+b+c+tail,a+"\n"+b+c2+tail},a+"\n"+b+c+tail)!=a1+b+c2+tail)
            throw new Exception("Block formatting was treated as user text or whitespace was lost");
        foreach(string bare in new[]{"text ", "\u00a0"," &nbsp; "}) {
            string one=a+bare+b,two=a+bare+c;
            if(MergeBranchBodies(new[]{one,two},a+b)!=one+two)
                throw new Exception("Significant top-level text was dropped");
        }
        Console.WriteLine("PASS adjacent edits, overlapping deletion, stable alternatives, moves and paragraph whitespace.");
    }
    static void TestProgressEdgeImages() {
        string a="<img src=\"/api/v1/tasks/9/attachments/1\">",b="<img src=\"/api/v1/tasks/9/attachments/2\">",
            c="<img src=\"/api/v1/tasks/9/attachments/3\">",d="<img src=\"/api/v1/tasks/9/attachments/4\">";
        string basis="<p>Old</p>",left="<p>"+a+"Old</p>",right="<p>Old"+b+"</p>",fresh="<p>New</p>";
        if(MergeBranchBodies(new[]{left,right,fresh},basis)!="<p>"+a+"New"+b+"</p>" ||
            MergeBranchBodies(new[]{fresh,right,left},basis)!="<p>"+a+"New"+b+"</p>")
            throw new Exception("Inline images replayed an obsolete paragraph during text correction");
        if(MergeBranchBodies(new[]{left,"<p>"+b+"Old</p>"},basis)!="<p>"+a+b+"Old</p>" ||
            MergeBranchBodies(new[]{right,"<p>Old"+a+"</p>"},basis)!="<p>Old"+b+a+"</p>")
            throw new Exception("Multiple images at one edge duplicated text or lost writer order");
        string styled="<p style=\"margin-left: 20px\">";
        if(MergeBranchBodies(new[]{styled+a+b+"Old"+c+"</p>",styled+a.Replace("/v1/","/v2/")+"New"+d+"</p>"},styled+"Old</p>")!=
            styled+a+b+"New"+c+d+"</p>")
            throw new Exception("Edge images lost their paragraph, order, or existing image de-duplication");
        foreach(string ambiguous in new[]{"<p>Ot"+b+"her</p>",styled+"Other</p>","<p><strong>Other</strong></p>","<p>"+b+"</p>","<p>Other</p>"}) {
            string merged=MergeBranchBodies(new[]{left,ambiguous,fresh},basis);
            if(merged!=left+ambiguous+fresh)throw new Exception("Ambiguous paragraph was silently rewritten: "+merged);
        }
        if(MergeBranchBodies(new[]{left,right},"<p><em>Old</em></p>")!=left+right)
            throw new Exception("Styled ancestor should keep separate alternatives");
        Console.WriteLine("PASS inline progress images, text corrections, author order and ambiguous fallback.");
    }
    static void TestOfflineAfterDeletion(string day) {
        const string early="2026-10-13T10:00:00Z",late="2026-10-13T11:00:00Z";
        foreach(bool reverse in new[]{false,true}) {
            var first=ProgressTestRecord(2,day,"member","FIRST","","tasktrace-empty-day-v1",reverse?early:late);
            var offline=ProgressTestRecord(3,day,"member","NEXT","","OLD01",reverse?late:early);
            var notes=new List<Dictionary<string,object>>{first,offline};
            var active=DailyHistory(notes).Single();
            string expected=reverse?"<p>FIRST</p><p>NEXT</p>":"<p>NEXT</p><p>FIRST</p>";
            if(!(active is ConcurrentProgress) || ProgressBody((string)active["comment"])!=expected ||
                ProgressBaseVersion(active)!=CommentDigest((string)(reverse?offline:first)["comment"]))
                throw new Exception("First save after deletion hid an offline revision");
            foreach(var invalid in new[]{ProgressTestRecord(4,day,"other","OLD01","","",early),
                ProgressTestRecord(4,"2026-10-12","member","OLD01","","",early)}) {
                if(DailyHistory(new List<Dictionary<string,object>>{first,offline,invalid}).Any(row=>row is ConcurrentProgress))
                    throw new Exception("Another user's or another day's revision was mistaken for a missing ancestor");
            }
            var legacy=ProgressTestRecord(3,day,"member","NEXT","","",reverse?late:early);
            if(DailyHistory(new List<Dictionary<string,object>>{first,legacy}).Single() is ConcurrentProgress)
                throw new Exception("Unrelated legacy revision linked to a first save");
        }
        Console.WriteLine("PASS first save after deletion and missing-parent offline edits in either order.");
    }
    static void TestConcurrentProgress(string day) {
        TestAdjacentProgressEdits();
        TestProgressEdgeImages();
        TestOfflineAfterDeletion(day);
        TestParallelParagraphs(day);
        const string time="2026-10-13T10:00:00.123Z";
        foreach(bool reverse in new[]{false,true}) {
            var top=ProgressTestRecord(1,day,"member","base","","",time);
            var a=ProgressTestRecord(reverse?2:3,day,"CHINA\\member","A","1","base","2026-10-13T18:00:00.123999999+08:00");
            var b=ProgressTestRecord(reverse?3:2,day,"member@example.test","a","1","base",time);
            string prefix="<div><p>Start</p></div>",suffix="<p>End</p>";
            string refHtml=SerializeProgressReferences(new[]{new ProgressReference{TaskId=99,Id="r"+new string('a',32),Date="2026-10-12",CommentIds=new List<long>{87},Html="<p>Quote</p>"}});
            a["comment"]=((string)a["comment"]).Replace("<p>A</p>",prefix+"<p>A<img src=\"/api/v1/tasks/99/attachments/42\"></p>"+suffix+refHtml);
            b["comment"]=((string)b["comment"]).Replace("<p>a</p>",prefix+"<p>B<img src=\"/api/v2/tasks/99/attachments/42\"></p>"+suffix+refHtml);
            var notes=new List<Dictionary<string,object>>{b,top,a};
            string raw=(string)b["comment"];
            var joined=DailyHistory(notes).Single();
            string html=(string)joined["comment"];
            if(!(joined is ConcurrentProgress) || ProgressBaseVersion(joined)!=CommentDigest(raw) || (string)b["comment"]!=raw)
                throw new Exception("Concurrent progress lost the exact primary SHA");
            if(ProgressBody(html,99)!=prefix+"<p>A<img src=\"/api/v1/tasks/99/attachments/42\"></p><p>B</p>"+suffix ||
                SplitProgressReferences(html,99).References.Count!=1)
                throw new Exception("Branch order, block boundaries, duplicate images or references: "+html);
            if(!new HashSet<long>(MergedIds(html)).SetEquals(new[]{1L,Convert.ToInt64(a["id"])}))
                throw new Exception("Missing branch ids in the reference snapshot");
            var all=TeamMergedIds(html).Concat(new[]{ReadFloatingTeamMarker(html).id}).ToList();
            if(!new HashSet<string>(all).SetEquals(new[]{"base","A","a"}))throw new Exception("Stable branch ids were lost or compared case-insensitively");
            notes.Add(ProgressTestRecord(4,day,"member","combined","",String.Join(",",all),time));
            if(ReadFloatingTeamMarker((string)DailyHistory(notes).Single()["comment"]).id!="combined")
                throw new Exception("Saving the reviewed day resurrected its source branches");
        }
        const string empty="tasktrace-empty-day-v1";
        var firstSaves=new List<Dictionary<string,object>>{
            ProgressTestRecord(1,day,"member","Z","",empty,time),
            ProgressTestRecord(2,day,"member","A","",empty,time),
            ProgressTestRecord(3,day,"other","B","",empty,time)
        };
        var displayed=DailyHistory(firstSaves);
        var firstDay=displayed.Single(row=>row is ConcurrentProgress);
        if(displayed.Count!=2 || ProgressBody((string)firstDay["comment"])!="<p>A</p><p>Z</p>" ||
            ProgressBaseVersion(firstDay)!=CommentDigest((string)firstSaves[0]["comment"]))
            throw new Exception("The shared empty day lost a first save or combined different authors");

        var left=ProgressTestRecord(8,day,"member","left","","missing",time);
        var right=ProgressTestRecord(7,day,"member","right","","missing",time);
        var history=new List<Dictionary<string,object>>{left,right};
        if(!(DailyHistory(history).Single() is ConcurrentProgress))throw new Exception("Missing base hid one of two shared edits");
        foreach(var invalid in new[]{
            ProgressTestRecord(10,day,"other","missing","","",time),
            ProgressTestRecord(10,"2026-10-12","member","missing","","",time),
            new Dictionary<string,object>{{"id",10},{"comment","ordinary"+FloatingTeamMarkerHtml("missing","member")}}
        }) {
            if(DailyHistory(history.Concat(new[]{invalid}).ToList()).Any(row=>row is ConcurrentProgress))
                throw new Exception("Unrelated author, date or discussion became a shared base");
        }
        history.Add(ProgressTestRecord(9,day,"member","child","","left",time));
        string nested=(string)DailyHistory(history).Single()["comment"];
        if(ProgressBody(nested)!="<p>child</p><p>right</p>" || !TeamMergedIds(nested).Contains("missing"))
            throw new Exception("Transitive siblings disappeared or the absorbed parent was shown: "+nested);
        if(MergeBranchBodies(new[]{"<p>X</p><p>X</p>","<p>X</p><p>X</p>"})!="<p>X</p><p>X</p>" ||
            MergeBranchBodies(new[]{"text <p>X</p>","text <p>Y</p>"})!="text <p>X</p>text <p>Y</p>")
            throw new Exception("Intentional lines or unwrapped text were lost");
        Console.WriteLine("PASS concurrent same-author branches, ordinal device-independent primary, SHA, images, references, ancestor and replay checks.");
    }
    internal static void TestProgressSync() {
        string day="2026-10-13";
        TestConcurrentProgress(day);
        var history=new List<Dictionary<string,object>>{
            ProgressTestRecord(40,day,"member","first","","","2026-10-13T08:00:00Z"),
            ProgressTestRecord(41,day,"member","second","42","first","2026-10-13T09:00:00Z"),
            ProgressTestRecord(42,day,"member","final","42,43","first,second","2026-10-13T10:00:00Z"),
            ProgressTestRecord(43,day,"owner","owner-final","42","first,second","2026-10-13T11:00:00Z"),
            ProgressTestRecord(44,"2026-10-12","member","yesterday","42","final","2026-10-13T12:00:00Z")
        };
        // A legacy comment with a valid base64 object but no id must not
        // supply a null dictionary key and prevent the entire calendar opening.
        var missing=ProgressTestRecord(55,day,"local","","","","2026-10-13T12:00:00Z");
        missing["comment"]=missing["comment"]+"<!--tasktrace-team:e30-->";
        if(DailyHistory(new List<Dictionary<string,object>>{missing}).Count!=1)throw new Exception("Malformed metadata hid a progress entry");
        var result=DailyHistory(history);
        if(!result.Select(note=>Convert.ToInt64(note["id"])).SequenceEqual(new long[]{43,42,44}))throw new Exception("Cross-device ids hid a member, another date, or the final revision");
        if(ProgressDates(history).Count!=2)throw new Exception("Calendar lost a progress date");
        var local=new List<Dictionary<string,object>>{
            ProgressTestRecord(8,day,"local","","9","","2026-10-13T09:00:00Z"),
            ProgressTestRecord(9,day,"local","","8","","2026-10-13T10:00:00Z")
        };
        if(DailyHistory(local).Count!=1 || Convert.ToInt64(DailyHistory(local)[0]["id"])!=9)throw new Exception("Legacy numeric references hid their successor");
        var oldPeer=new List<Dictionary<string,object>>{
            ProgressTestRecord(90,day,"member","previous","","","2026-10-13T09:00:00Z"),
            ProgressTestRecord(20,day,"CHINA\\\\member","newest","90","","2026-10-13T10:00:00Z")
        };
        // The older version has a later wall-clock time in its own time zone.
        oldPeer[0]["created"]="2026-10-13T17:00:00+08:00";
        oldPeer.Add(oldPeer[1]); // A concurrent paginated read can repeat a row.
        if(DailyHistory(oldPeer).Count!=1 || Convert.ToInt64(DailyHistory(oldPeer)[0]["id"])!=20)throw new Exception("Legacy peer final progress or duplicate page handling failed");
        Console.WriteLine("PASS independent comment ids, owner/member isolation, stable revision history, calendar dates and legacy numeric references.");
    }
}
internal static class FloatingProgressSyncTests {
    [STAThread] static int Main() {
        try {FloatingWindow.TestProgressSync();return 0;}
        catch(Exception error){Console.Error.WriteLine(error);return 1;}
    }
}
'@
$harness=Join-Path $testRoot 'FloatingProgressSyncTests.cs'
[IO.File]::WriteAllText($harness,$source,[Text.UTF8Encoding]::new($false))
$compiler=Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
$binary=Join-Path $testRoot 'FloatingProgressSyncTests.exe'
$sources=@(Get-ChildItem -LiteralPath $PSScriptRoot -Filter 'Floating*.cs' | ForEach-Object FullName)
& $compiler /nologo /target:exe /platform:x64 /optimize+ /main:FloatingProgressSyncTests /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Net.Http.dll /reference:System.Web.Extensions.dll /reference:System.Web.dll ('/out:'+$binary) @sources $harness
if($LASTEXITCODE -ne 0){throw 'Floating progress synchronization test compilation failed.'}
$stdout=Join-Path $testRoot 'results.txt';$stderr=Join-Path $testRoot 'errors.txt'
$process=Start-Process -FilePath $binary -WindowStyle Hidden -PassThru -RedirectStandardOutput $stdout -RedirectStandardError $stderr
if(!$process.WaitForExit(60000)){ $process.Kill();throw 'Floating progress synchronization test timed out.' }
$process.WaitForExit();$process.Refresh()
Get-Content -LiteralPath $stdout
$exitCode=$process.ExitCode;if($null -eq $exitCode){$exitCode=if((Get-Item -LiteralPath $stderr).Length -eq 0){0}else{1}}
if($exitCode -ne 0){Get-Content -LiteralPath $stderr;throw ('Floating progress synchronization test failed: '+$exitCode)}
Write-Output ('Results: '+$stdout)
