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
    static void TestQuotedRecordIdentity() {
        string source="<p>Original</p>"+FloatingTeamMarkerHtml("quoted","alice");
        string own=FloatingTeamMarkerHtml("actual","bob");
        foreach(string html in new[]{
            "<ul><li data-id=\"entry\"><aside data-tasktrace-outstanding-note=\"true\">"+source+"</aside></li></ul>",
            "<h3 data-tasktrace-comment-type=\"outstanding\">List</h3><ul><li>"+source+"</li></ul>",
            "<h3 data-tasktrace-comment-type=\"outstanding\">List</h3><ul><li>One</li>"+source+"</ul>",
            "<section data-tasktrace-review-change=\"1\"><div data-review-field=\"after\">"+source+"</div></section>",
            "<blockquote data-tasktrace-reference=\"1\"><blockquote>"+source+"</blockquote></blockquote>"
        }) {
            if(ReadFloatingTeamMarker(html)!=null)throw new Exception("Copied content took ownership of this record.");
            foreach(string record in new[]{html+own,"<p>Before</p>"+own+html}) {
                var marker=ReadFloatingTeamMarker(record);
                if(marker==null || marker.id!="actual" || marker.author!="bob")throw new Exception("Record lost its own author.");
            }
        }
        Console.WriteLine("PASS copied checklist, activity and progress reference identities.");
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
    static void TestProgressLines() {
        string a="<img src=\"/api/v1/tasks/9/attachments/1\">",b="<img src=\"/api/v1/tasks/9/attachments/2\">",
            c="<img src=\"/api/v1/tasks/9/attachments/3\">";
        string opening="<p style=\"margin-left: 12px\">";
        Action<string,string,string,string> verify=delegate(string prior,string left,string right,string expected) {
            string original=opening+prior+"</p>",one=opening+left+"</p>",two=opening+right+"</p>";
            foreach(var pair in new[]{new[]{one,two},new[]{two,one}}) {
                string merged=MergeBranchBodies(pair,original);
                if(merged!=opening+expected+"</p>")throw new Exception("Misaligned progress for "+prior+": "+merged);
            }
        };
        verify("HEAD<br>A<br>B<br>TAIL","HEAD<br>X<br>B<br>TAIL","HEAD<br>A<br>Y<br>TAIL","HEAD<br>X<br>Y<br>TAIL");
        verify("A<br><br>B","X<br><br>B","A<br><br>Y","X<br><br>Y");
        verify("A<br/>B<br />C","X<br/>B<br />Z","A<br/>Y<br />Z","X<br/>Y<br />Z");
        verify("A<br>B","X<br>B","A<br>Y","X<br>Y");
        verify("A<br>B","X<br>B","A<br>B<br>C","X<br>B<br>C");
        verify("A<br>B","A<br>X<br>B","A<br>Y","A<br>X<br>Y");
        verify("A","A<br>B","X","X<br>B");
        verify("A<br>B<br>C","A<br>C","X<br>B<br>C","X<br>C");
        verify("A<br>B","A<br>"+a+"<br>B","X<br>B","X<br>"+a+"<br>B");
        verify("A<br>B","A<br><br>B","A<br>Y","A<br><br>Y");
        string lines="<p>A<br>B</p>",updated="<p>X<br>B</p>",appended="<p>A<br>B<br>C</p>";
        if(MergeOutstandingHtml(lines,updated,appended)!="<p>X<br>B<br>C</p>" ||
           MergeOutstandingHtml(lines,appended,updated)!="<p>X<br>B<br>C</p>")throw new Exception("Lost outstanding line");
        string picture="<p>A"+a+"<br>B</p>",caption="<p>X<br>B<br>C</p>",combinedCaption="<p>X"+a+"<br>B<br>C</p>";
        if(MergeOutstandingHtml(lines,picture,caption)!=combinedCaption ||
            MergeOutstandingHtml(lines,caption,picture)!=combinedCaption ||
            MergeOutstandingHtml(lines,picture,combinedCaption)!=combinedCaption)
            throw new Exception("Independent caption, picture and extra line did not survive a retry");
        foreach(string contestedCaption in new[]{"<p>Y"+a+"<br>B</p>","<p>A<br>B"+a+"</p>"}) {
            bool review=false;
            try {MergeOutstandingHtml(lines,contestedCaption,combinedCaption);} catch(Exception error) {review=error.GetType()==typeof(Exception);}
            if(!review)throw new Exception("Competing caption or moved image was accepted");
        }
        var edits=new[]{"<p>X<br>B<br>C</p>","<p>A<br>C</p>","<p>A<br>B<br>C<br>D</p>"};
        foreach(string order in new[]{"012","021","102","120","201","210"}) {
            if(MergeBranchBodies(order.Select(ch=>edits[ch-'0']),"<p>A<br>B<br>C</p>")!="<p>X<br>C<br>D</p>")
                throw new Exception("Lost one of three concurrent line edits in order "+order);
        }
        foreach(string order in new[]{"012","021","102","120","201","210"}) {
            var entries=order.Select(ch=>"<p>Top"+ch+"<br>A<br>B<br>End"+ch+"</p>");
            string expected="<p>"+String.Join("<br>",order.Select(ch=>"Top"+ch))+"<br>A<br>B<br>"+
                String.Join("<br>",order.Select(ch=>"End"+ch))+"</p>";
            if(MergeBranchBodies(entries,lines)!=expected)throw new Exception("Wrong insertion order: "+order);
        }
        string live="<p>Top<br>A<br>B<br>Bottom"+a+"</p>",mine="<p>Start<br>A<br>B<br>End"+b+"</p>";
        string both="<p>Top<br>Start<br>A<br>B<br>Bottom"+a+"<br>End"+b+"</p>";
        if(MergeOutstandingHtml(lines,mine,live)!=both || MergeOutstandingHtml(lines,mine,both)!=both)
            throw new Exception("Outstanding line duplicated on retry");
        Func<string,string> para=letters=>String.Concat(letters.Select(ch=>"<p>"+ch+"</p>"));
        foreach(var tc in new[]{
            new[]{"AB","ABC","AXC","AXC"},new[]{"AB","CAB","CYB","CYB"},new[]{"AB","AXB","YXB","YXB"},
            new[]{"AB","ABCD","AXC","AXCD"},new[]{"AB","ABC","AXCD","AXCD"},new[]{"AB","DCAB","CYB","DCYB"},
            new[]{"AB","CAB","DCYB","DCYB"},new[]{"AB","ABDC","AXC","AXDC"},new[]{"AB","CDAB","CYB","CDYB"},
            new[]{"AB","ABC","AXCC","AXCC"},new[]{"AB","CAB","AXC","CAXC"},new[]{"A","CAD","CXD","CXD"}
        }) {
            var drafts=new[]{para(tc[1]),para(tc[2])};
            if(MergeBranchBodies(drafts,para(tc[0]))!=para(tc[3]) || MergeBranchBodies(drafts.Reverse(),para(tc[0]))!=para(tc[3]))
                throw new Exception("Shared insertion misplaced: "+String.Join(" / ",tc));
        }
        verify("caption"+a,"revised"+a,"caption","revised");
        verify("A"+a+"B","X"+a+"B","A"+a+"Y","X"+a+"Y");
        verify("A"+a+"B","X"+a+"B","A"+b+"B","X"+b+"B");
        string fallback=a.Replace("<img ","<img data-tasktrace-src=\"\" ");
        verify("A"+fallback+"B","X"+fallback+"B","A"+fallback+"Y","X"+fallback+"Y");
        verify("caption"+a,"updated"+a,"caption"+a+b,"updated"+a+b);
        verify(a+"<br>B",a+b+"<br>B",a+"<br>Y",a+b+"<br>Y");
        verify(a+"A<br>B","A<br>B",a+"A<br>B"+b,"A<br>B"+b);
        verify("A&amp;B<br><br>C","X&amp;Y<br><br>C","A&amp;B<br>中间<br>C","X&amp;Y<br>中间<br>C");

        Action<string,string,string> separate=delegate(string prior,string left,string right) {
            string original="<p>"+prior+"</p>",one="<p>"+left+"</p>",two="<p>"+right+"</p>";
            foreach(var pair in new[]{new[]{one,two},new[]{two,one}}) {
                if(MergeBranchBodies(pair,original)!=MergeBranchBodies(pair))
                    throw new Exception("Ambiguous lines or moved pictures were combined: "+prior+" vs "+left+" / "+right);
            }
        };
        separate("A<br>B","X<br>B","Y<br>B");
        separate("A<br>B","A","A<br>Y");
        separate("A","A<br>X<br>Y","A<br>Y<br>Z");
        separate("A","A<br>X"+a,"A<br>Y"+a);
        separate("A","A<br>X","A<br><br>Y");
        separate("A<br>B","A<br>X<br>B","A<br>Y<br>B");
        separate("A<br>A","A<br>A<br>B","Y<br>A");
        separate("A"+a+"<br>B","X"+a+"<br>B","A<br>B<br>"+a);
        separate("A<br>B","B<br>A","A<br>Y");
        separate("A<br>B","<br>B","A<br>");
        separate("A<br>B","X<br>B","A<br><br>Y");
        separate("A<br>B","X<br>B","A<br/>Y");
        separate("A<br>B","&nbsp;<br>B","A<br>");
        separate("A<br>B","<em>A</em><br>B","A<br>Y");
        separate("A<br>B","X<br class=\"break\">B","A<br>Y");
        separate("A"+a+"B","A"+b+"B","A"+c+"B");
        separate("A"+a+"B","AB","X"+a+"B");
        separate("A<br>B",a+"A<br>B","A<br>B"+a.Replace("/v1/","/v2/"));
        separate("A"+a+"B<br>C","A<br>B"+a+"C","A"+a+"B<br>D");
        separate(a+b+"A<br>B",b+"A<br>B"+a.Replace("/v1/","/v2/"),a+b+"A<br>Y");
        string styled="<p class=\"new\">X<br>B</p>",other="<p>A<br>Y</p>";
        if(MergeBranchBodies(new[]{styled,other},"<p>A<br>B</p>")!=styled+other)
            throw new Exception("Changed paragraph attributes were lost");
        Console.WriteLine("PASS separate progress lines, blank lines, adjacent images, image moves and competing edits.");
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
    static Dictionary<string,object> ProgressTestEdit(string day,long id,string key,string parents,string body) {
        var note=ProgressTestRecord(id,day,"member",key,"",parents,"2026-10-13T11:00:00Z");
        note["comment"]=((string)note["comment"]).Replace("<p>"+key+"</p>",body);
        return note;
    }
    static void TestStaggeredProgressReview(string day) {
        const string start="<p>A0</p><p>B0</p><p>C0</p><p>D0</p>";
        foreach(string prefix in new[]{"<p>A2</p><p>B1</p>","<p>B1</p>","<p>A0</p><p>B1</p>","<p>A2</p><p>B2</p>","<p>A1</p><p>B2</p>"}) {
            var notes=new List<Dictionary<string,object>> {
                ProgressTestEdit(day,1,"base","",start),
                ProgressTestEdit(day,2,"L","base",start.Replace("A0","A1")),
                ProgressTestEdit(day,3,"R","base",start.Replace("B0","B1")),
                ProgressTestEdit(day,4,"review","L,R,base",prefix+"<p>C0</p><p>D0</p>"),
                ProgressTestEdit(day,5,"local","L,base",start.Replace("A0","A1").Replace("C0","C1")),
                ProgressTestEdit(day,6,"offline","base",start.Replace("D0","D1"))
            };
            Func<string> display=()=>ProgressBody((string)DailyHistory(notes).Single()["comment"]);
            string expected=prefix+"<p>C1</p><p>D1</p>";
            if(display()!=expected)throw new Exception("Staggered review restored old text: "+display());
            notes.Reverse();
            if(display()!=expected)throw new Exception("Staggered review depends on local order");
            const string parents="review,local,offline,L,R,base";
            notes.Add(ProgressTestEdit(day,7,"next1",parents,expected.Replace("C1","C2")));
            notes.Add(ProgressTestEdit(day,8,"next2",parents,expected.Replace("D1","D2")));
            if(display()!=prefix+"<p>C2</p><p>D2</p>")throw new Exception("Earlier review changed after another save: "+display());
        }
        Console.WriteLine("PASS staggered review, paragraph removal, reversal and next daily round.");
    }
    static void TestRepeatedProgressRounds(string day) {
        const string first="<p>A1</p><p>B1</p><p>C0</p>",second="<p>A2</p><p>B2</p><p>C0</p>";
        const string initial="<p>A0</p><p>B0</p><p>C0</p>";
        string oldQuote=SerializeProgressReferences(new[]{new ProgressReference{TaskId=99,Id="r"+new string('a',32),
            Date="2026-10-12",CommentIds=new List<long>{77},Html="<p>Old quote</p>"}});
        string liveQuote=oldQuote.Replace(new string('a',32),new string('b',32)).Replace("Old quote","Active quote");
        foreach(string baseline in new[]{"single","empty","offline","third"}) {
            bool empty=baseline=="empty";
            string previous=empty?EmptyProgressDay:"I";
            var notes=new List<Dictionary<string,object>>();
            if(!empty)notes.Add(ProgressTestEdit(day,1,"I","",initial));
            notes.Add(ProgressTestEdit(day,3,"L",previous,(empty?"<p>A1</p>":initial.Replace("A0","A1"))+oldQuote));
            notes.Add(ProgressTestEdit(day,2,"R",previous,empty?"<p>B1</p><p>C0</p>":initial.Replace("B0","B1")));
            string parents=previous+",L,R";
            string current=first;
            string expected=second.Replace("C0","C1");
            if(baseline=="third") {
                notes.Add(ProgressTestEdit(day,4,"X",parents,first.Replace("A1","A2")));
                notes.Add(ProgressTestEdit(day,5,"Y",parents,first.Replace("B1","B2")));
                parents="X,Y";
                current=second;
                expected="<p>A3</p><p>B3</p><p>C1</p>";
            }
            notes.Add(ProgressTestEdit(day,9,"U",parents,(baseline=="third"?current.Replace("A2","A3"):current.Replace("A1","A2"))+liveQuote));
            notes.Add(ProgressTestEdit(day,8,"V",parents,baseline=="third"?current.Replace("B2","B3"):current.Replace("B1","B2")));
            bool offline=baseline=="offline";
            var latest=ProgressTestEdit(day,7,"W",offline?"I":parents,(offline?initial:current).Replace("C0","C1"));
            notes.Add(latest);
            foreach(bool reverse in new[]{false,true}) {
                if(reverse)notes.Reverse();
                var active=DailyHistory(notes).Single();
                string html=(string)active["comment"];
                if(!(active is ConcurrentProgress) || ProgressBody(html,99)!=expected ||
                    ProgressBaseVersion(active)!=CommentDigest((string)latest["comment"]) ||
                    html.Contains("Old quote") || SplitProgressReferences(html,99).References.Single().Html!="<p>Active quote</p>" ||
                    !TeamMergedIds(html).Contains("U") || !TeamMergedIds(html).Contains("V"))
                    throw new Exception("Repeated progress round "+baseline+" replayed history or lost source metadata: "+html);
            }
        }
        Console.WriteLine("PASS repeated daily progress rounds, concurrent first saves, offline subgroup, live references and primary digest.");
    }
    static void TestGroupedProgressReview(string day) {
        Func<string,string> body=s=>"<p>"+s.Replace(" ","</p><p>")+"</p>";
        foreach(var c in new[]{
            new[]{"A2 B1","A1 B2 C0 D0 E0","L,R,base","A2 B2 C1 D1 E0"},
            new[]{"A0 B1","A1 B0 C0 D0 E0","L,R,base","A0 B0 C1 D1 E0"},
            new[]{"B1","A1 B2 C0 D0 E0","L,R,base","B2 C1 D1 E0"},
            new[]{"A2 B1","A1 B0 C0 D0 E1","L,base","A2 B1 C1 D1 E1"},
            new[]{"A2 B1","A3 B1 C0 D0 E0","L,R,base","A2 A3 B1 C1 D1 E0"}
        }) {
            var notes=new List<Dictionary<string,object>> {
                ProgressTestEdit(day,1,"base","",body("A0 B0 C0 D0 E0")),
                ProgressTestEdit(day,2,"L","base",body("A1 B0 C0 D0 E0")),
                ProgressTestEdit(day,3,"R","base",body("A0 B1 C0 D0 E0")),
                ProgressTestEdit(day,4,"review","L,R,base",body(c[0]+" C0 D0 E0")),
                ProgressTestEdit(day,5,"sideL","L,base",body("A1 B0 C1 D0 E0")),
                ProgressTestEdit(day,6,"sideR","R,base",body("A0 B1 C0 D1 E0")),
                ProgressTestEdit(day,7,"second",c[2],body(c[1]))
            };
            Func<string> display=()=>ProgressBody((string)DailyHistory(notes).Single()["comment"]);
            if(display()!=body(c[3]))throw new Exception("Grouped edits expected "+c[3]+", got "+display());
            notes.Reverse();
            const string parents="review,sideL,sideR,second,L,R,base";
            notes.Add(ProgressTestEdit(day,8,"later",parents,body(c[3].Replace("C1","C2"))));
            notes.Add(ProgressTestEdit(day,9,"last",parents,body(c[3].Replace("D1","D2"))));
            if(display()!=body(c[3].Replace("C1 D1","C2 D2")))throw new Exception("Grouped history changed: "+display());
        }
        Console.WriteLine("PASS grouped edits on both sides of a daily review and the next save.");
    }

    static void TestOverlappingProgressReview(string day) {
        const string start="<p>A0</p><p>B0</p><p>C0</p><p>D0</p><p>E0</p>";
        foreach(string review in new[]{"<p>A2</p><p>B2</p>","<p>A0</p><p>B0</p>","<p>B2</p>"}) {
            var notes=new List<Dictionary<string,object>> {
                ProgressTestEdit(day,1,"base","",start),
                ProgressTestEdit(day,2,"L","base",start.Replace("A0","A1")),
                ProgressTestEdit(day,3,"R","base",start.Replace("B0","B1")),
                ProgressTestEdit(day,4,"review","L,R,base",review+"<p>C0</p><p>D0</p><p>E0</p>"),
                ProgressTestEdit(day,5,"sideL","L,base",start.Replace("A0","A1").Replace("C0","C1")),
                ProgressTestEdit(day,6,"sideR","R,base",start.Replace("B0","B1").Replace("D0","D1"))
            };
            Func<string> display=()=>ProgressBody((string)DailyHistory(notes).Single()["comment"]);
            string expected=review+"<p>C1</p><p>D1</p><p>E1</p>";
            if(display()!=expected.Replace("E1","E0"))throw new Exception("Overlapping edits restored old text: "+display());
            notes.Add(ProgressTestEdit(day,7,"offline","base",start.Replace("E0","E1")));
            notes.Reverse();
            if(display()!=expected)throw new Exception("Offline edits changed a previous correction: "+display());
            const string parents="review,sideL,sideR,offline,L,R,base";
            notes.Add(ProgressTestEdit(day,8,"next1",parents,expected.Replace("C1","C2")));
            notes.Add(ProgressTestEdit(day,9,"next2",parents,expected.Replace("D1","D2")));
            if(display()!=expected.Replace("C1","C2").Replace("D1","D2"))
                throw new Exception("Overlapping edits were not preserved in the next round: "+display());
        }
        Console.WriteLine("PASS corrections to two independent branches while offline edits arrive.");
    }
    static void TestProgressConnections(string day) {
        var offline=ProgressTestEdit(day,3,"NEXT","deleted-2","<p>Next</p>");
        var first=ProgressTestEdit(day,4,"FIRST","deleted-1","<p>First</p>");
        var notes=new List<Dictionary<string,object>>{offline,first};
        if(ProgressBody((string)DailyHistory(notes).Single()["comment"])!="<p>First</p><p>Next</p>")
            throw new Exception("Two independent deleted parents lost one offline edit");
        var archived=ProgressTestEdit(day,2,"deleted-2","","<p>Archived</p>");
        archived["progress_archived"]=true;
        notes.Add(archived);
        notes[1]=ProgressTestEdit(day,4,"FIRST",EmptyProgressDay,"<p>First</p>");
        if(ProgressBody((string)DailyHistory(notes).Single()["comment"])!="<p>First</p><p>Next</p>")
            throw new Exception("Archived ancestor hid an offline edit or replayed removed content");
        notes=new List<Dictionary<string,object>>{
            ProgressTestEdit(day,1,"one","","<p>First root</p>"),
            ProgressTestEdit(day,2,"two","","<p>Other root</p>"),
            ProgressTestEdit(day,3,"three","","<p>Unrelated root</p>"),
            ProgressTestEdit(day,4,"A","one,two","<p>Bridge</p>"),
            ProgressTestEdit(day,5,"B","two","<p>Indirect</p>"),
            ProgressTestEdit(day,6,"C","one","<p>Primary</p>"),
            ProgressTestEdit(day,7,"D0","three","<p>Disconnected</p>")
        };
        notes[6]["created"]="2026-10-13T09:00:00Z";
        var merged=DailyHistory(notes).Single();
        if(ProgressBody((string)merged["comment"])!="<p>Bridge</p><p>Indirect</p><p>Primary</p>" ||
            TeamMergedIds((string)merged["comment"]).Contains("three"))
            throw new Exception("Newest branch lost its indirectly connected peer or admitted a disconnected edit");
        Console.WriteLine("PASS distinct deleted parents, archived first record and transitive branch selection.");
    }
    static void TestProgressAncestryBounds(string day) {
        var index=new Dictionary<string,ProgressRevision>();
        Action<string,string> add=(key,parents)=>index[key]=new ProgressRevision(ProgressTestEdit(day,index.Count+1,key,parents,"<p>"+key+"</p>"));
        add("cycle1","cycle2"); add("cycle2","cycle1"); add("latest","cycle2");
        if(CommonProgressBody(new HashSet<string>{"cycle1","cycle2","latest"},new ProgressMergeWork(index))!=null ||
            CommonProgressBody(new HashSet<string>{"missing"},new ProgressMergeWork(index))!=null)
            throw new Exception("A malformed ancestor supplied a baseline");
        index.Clear();
        add("initial","");
        string previous="initial";
        for(int layer=0;layer<33;layer++) {
            add("a"+layer,previous); add("b"+layer,previous);
            previous="a"+layer+",b"+layer;
        }
        if(CommonProgressBody(index["a32"].Ancestors(index),new ProgressMergeWork(index))==null ||
            CommonProgressBody(new HashSet<string>(index["a32"].Ancestors(index)){"a32","b32"},new ProgressMergeWork(index))!=null)
            throw new Exception("Unexpected progress merge depth limit");
        index.Clear();
        add("one",""); add("two","");
        if(CommonProgressBody(new HashSet<string>{"one","two"},new ProgressMergeWork(index))!=null)
            throw new Exception("Unrelated records supplied a historical baseline");
        // An outer round plus 255 sibling subgroups exhausts this merge's
        // budget. A further group must not receive a fresh budget.
        var branches=new HashSet<string>();
        for(int i=0;i<256;i++) {
            string id="prior"+i;
            add(id,"one"); add("l"+i,id); add("r"+i,id);
            branches.Add(id); branches.Add("l"+i); branches.Add("r"+i);
            if(i==254 && CommonProgressBody(branches,new ProgressMergeWork(index))==null)
                throw new Exception("Valid group at the work limit was discarded");
        }
        if(CommonProgressBody(branches,new ProgressMergeWork(index))!=null)
            throw new Exception("Subgroup merge exceeded its shared work limit");
        Console.WriteLine("PASS cyclic or missing ancestors and bounded historical merges.");
    }
    static void TestMissingProgressSource(string day) {
        const string text="<p>Correction</p>",snapshot="<p>Quoted</p><p><img src=\"/api/v1/tasks/99/attachments/4\"></p>";
        const string emptyIds="data-comment-ids=\"\"",flag=" data-tasktrace-source-missing=\"1\"";
        string quote="<blockquote data-tasktrace-reference=\"1\" data-reference-id=\"r"+new string('c',32)+"\" "+
            "data-task-id=\"99\" data-date=\"2026-10-12\" "+emptyIds+flag+"><p><strong>引用 2026-10-12 的进展</strong> "+
            "<span>原记录已不可用</span></p><div data-tasktrace-reference-content=\"1\">"+snapshot+"</div></blockquote>";
        string saved=quote;
        for(int i=0;i<3;i++) {
            var parts=SplitProgressReferences(text+saved,99);
            var item=parts.References.Single().Copy();
            if(parts.Body!=text || item.Html!=snapshot || !item.SourceMissing || item.CommentIds.Count!=0 ||
                !item.ToString().Contains("原记录已不可用") || !item.ToString().Contains("[图片]"))
                throw new Exception("A deleted source lost its frozen reference or leaked into the daily text");
            saved=SerializeProgressReferences(new[]{item,item.Copy()});
            if(saved!=quote || saved.Contains("#comment-"))throw new Exception("Saving a missing source invented a link or lost the snapshot");
        }
        foreach(string bad in new[]{quote.Replace(flag,""),quote.Replace(flag,flag+flag),quote.Replace(emptyIds,""),
            quote.Replace(emptyIds,"data-comment-ids=\"7\""),quote.Replace(flag," data-tasktrace-source-missing=\"0\""),
            quote.Replace("data-task-id=\"99\"","data-task-id=\"98\""),quote.Replace("2026-10-12","2026-02-31"),
            quote.Replace("reference-content=\"1\"","reference-content=\"2\"")}) {
            var parts=SplitProgressReferences(bad,99);
            if(parts.Body!=bad || parts.References.Count!=0)throw new Exception("Malformed missing-source wrapper was consumed");
        }
        var origin=ProgressTestEdit("2026-10-12",7,"older","","<p>Unrelated</p>");
        var notes=new List<Dictionary<string,object>>{origin,ProgressTestEdit(day,8,"follow","",text+quote)};
        if(VisibleProgressCitations(99,"2026-10-12",notes).Count!=0)throw new Exception("A removed source pointed at another local comment");
        string normal=SerializeProgressReferences(new[]{new ProgressReference{TaskId=99,Id="r"+new string('b',32),
            Date="2026-10-12",CommentIds=new List<long>{7,5},Html=snapshot}});
        notes[1]=ProgressTestEdit(day,8,"follow","",text+quote+normal);
        if(!normal.Contains("data-comment-ids=\"5,7\"") || !normal.Contains("/tasks/99#comment-7") ||
            normal.Contains("source-missing") || VisibleProgressCitations(99,"2026-10-12",notes).Single().Id!=8)
            throw new Exception("An ordinary reference lost its link or backlink");
        Console.WriteLine("PASS missing-source snapshots, image and draft round-trip, malformed markup and live backlinks.");
    }
    static void TestHistoricalProgressGroups(string day) {
        const string round="<p>A2</p><p>B2</p><p>C1</p>";
        var rows=new List<Dictionary<string,object>> {
            ProgressTestEdit(day,1,"base","","<p>A0</p><p>B0</p><p>C0</p>"),
            ProgressTestEdit(day,2,"L","base","<p>A1</p><p>B0</p><p>C0</p>"),
            ProgressTestEdit(day,3,"R","base","<p>A0</p><p>B1</p><p>C0</p>"),
            ProgressTestEdit(day,4,"U","base,L,R","<p>A2</p><p>B1</p><p>C0</p>"),
            ProgressTestEdit(day,5,"V","base,L,R","<p>A1</p><p>B2</p><p>C0</p>"),
            ProgressTestEdit(day,6,"W","base","<p>A0</p><p>B0</p><p>C1</p>")
        };
        Func<string> display=()=>ProgressBody((string)DailyHistory(rows).Single()["comment"]);
        if(display()!=round)throw new Exception("Offline contribution was lost before the new round");
        rows.Add(ProgressTestEdit(day,7,"X","base,L,R,U,W,V",round.Replace("A2","A3")));
        rows.Add(ProgressTestEdit(day,8,"Y","base,L,R,U,W,V",round.Replace("B2","B3")));
        if(display()!="<p>A3</p><p>B3</p><p>C1</p>")throw new Exception("Historical subgroup replayed stale paragraphs: "+display());
        foreach(string parent in new[]{"removed1","removed2"}) {
            rows.Clear();
            rows.Add(ProgressTestEdit(day,1,"A","removed1","<p>A1</p>"));
            rows.Add(ProgressTestEdit(day,2,"B",parent,"<p>B1</p>"));
            if(display()!="<p>A1</p><p>B1</p>")throw new Exception("Missing parents hid a live contribution");
            string parents=parent=="removed1"?"A,B,removed1":"A,B,removed1,removed2";
            rows.Add(ProgressTestEdit(day,3,"X",parents,"<p>A2</p><p>B1</p>"));
            rows.Add(ProgressTestEdit(day,4,"Y",parents,"<p>A1</p><p>B2</p>"));
            if(display()!="<p>A2</p><p>B2</p>")throw new Exception("Missing ancestors invalidated known historical siblings: "+display());
        }
        foreach(bool competing in new[]{false,true}) {
            rows.Clear();
            rows.Add(ProgressTestEdit(day,1,"base","","<p>A0</p><p>B0</p><p>C0</p>"));
            rows.Add(ProgressTestEdit(day,2,"s","base","<p>A1</p><p>B0</p><p>C0</p>"));
            rows.Add(ProgressTestEdit(day,3,"t","s","<p>A2</p><p>B0</p><p>C0</p>"));
            rows.Add(ProgressTestEdit(day,4,"a","t","<p>A3</p><p>B0</p><p>C0</p>"));
            rows.Add(ProgressTestEdit(day,5,"x","base,t,s,a","<p>A4</p><p>B0</p><p>C0</p>"));
            rows.Add(ProgressTestEdit(day,6,"y","t",competing?"<p>Other</p><p>B0</p><p>C0</p>":"<p>A2</p><p>B0</p><p>C0</p>"));
            rows.Add(ProgressTestEdit(day,7,"l","base,s","<p>A1</p><p>B1</p><p>C0</p>"));
            rows.Add(ProgressTestEdit(day,8,"offline","base","<p>A0</p><p>B0</p><p>C1</p>"));
            string expected="<p>A4</p>"+(competing?"<p>Other</p>":"")+"<p>B1</p><p>C1</p>";
            rows.Reverse();
            if(display()!=expected)throw new Exception("Unequal offline edits lost a change or replayed an older version: "+display());
        }
        Console.WriteLine("PASS nested historical subgroups and later edits after missing or unrelated deleted parents.");
    }
    static void TestConcurrentProgress(string day) {
        TestHistoricalProgressGroups(day);
        TestMissingProgressSource(day);
        TestRepeatedProgressRounds(day);
        TestStaggeredProgressReview(day);
        TestOverlappingProgressReview(day);
        TestGroupedProgressReview(day);
        TestProgressConnections(day);
        TestProgressAncestryBounds(day);
        TestQuotedRecordIdentity();
        TestAdjacentProgressEdits();
        TestProgressEdgeImages();
        TestProgressLines();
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
