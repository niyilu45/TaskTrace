param([string]$OutputDirectory = '.local-build/floating-outstanding-image-tests')
$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path $PSScriptRoot -Parent
$testRoot = [IO.Path]::GetFullPath((Join-Path $repoRoot $OutputDirectory))
$expectedRoot = [IO.Path]::GetFullPath((Join-Path $repoRoot '.local-build')).TrimEnd('\') + '\'
if (!$testRoot.StartsWith($expectedRoot, [StringComparison]::OrdinalIgnoreCase)) { throw 'Test output must remain inside .local-build.' }
$testRoot = Join-Path $testRoot ([Guid]::NewGuid().ToString('N'))
[void][IO.Directory]::CreateDirectory($testRoot)
# Isolated native rows and an in-memory HTTP handler; no installed data or network.
$source = @"
using System;
using System.Collections.Generic;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Net;
using System.Net.Http;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Threading.Tasks;
using System.Windows.Forms;
internal sealed partial class FloatingWindow {
    internal FloatingWindow(string isolatedDirectory,HttpMessageHandler handler){root=isolatedDirectory;data=isolatedDirectory;url="http://127.0.0.1:3456";http=new HttpClient(handler);token="isolated";Opacity=0;ShowInTaskbar=false;Size=new Size(800,500);Controls.Add(tasks);InitializeSimpleOutstanding();simpleDetailsTesting=true;}
    static void Require(bool value,string message){if(!value)throw new Exception(message);}
    static string Picture(Color color){using(var bitmap=new Bitmap(8,8)){using(var graphics=Graphics.FromImage(bitmap))graphics.Clear(color);using(var stream=new MemoryStream()){bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);return "data:image/png;base64,"+Convert.ToBase64String(stream.ToArray());}}}
    List<GalleryImage> Images(string body,string note=null){var images=new List<GalleryImage>();CollectImages(images,body,"正文");CollectImages(images,note,"备注");return images;}
    void Row(TreeNode node,int count,string message){Require(node.Text.Contains("遗留事项正文")&&!node.Text.Contains("仅在编辑窗可见的备注"),message+": note text leaked into the floating row");Require(count==0?!Regex.IsMatch(node.Text,@"\d+ 张图片"):node.Text.Contains(count+" 张图片"),message+": wrong picture count in row: "+node.Text.Trim());Require(tasks.SimpleImageAvailable(node)==(count>0),message+": picture link availability disagreed with count");var state=(OutstandingLeaf)node.Tag;Require(node.Text.Contains("(注)")==HasOutstandingNote(state.NoteHtml),message+": note indicator was missing or stale");Require(OutstandingImageCount(state)==count && Images(OutstandingImageHtml(state)).Count==count,message+": clicked gallery payload disagreed with the row count");node.EnsureVisible();tasks.Refresh();Require(tasks.SimpleImageBounds(node).IsEmpty==(count==0),message+": picture link bounds were missing/stale");}
    static void OutstandingParagraphCases(){
        const string a="<p>A</p>",b="<p>B</p>",c="<p>C</p>",d="<p>D</p>",x="<p>X</p>",y="<p>Y</p>",z="<p>Z</p>";
        const string src=a+b+c,pic="<p><img src='/api/v1/tasks/42/attachments/5'></p>";
        foreach(var check in new[]{
            new[]{a+x+c,src+d,a+x+c+d},
            new[]{a+x+c,b+c,x+c},
            new[]{a+x+c,a+b,a+x},
            new[]{a+x+c,a+pic+b+c,a+pic+x+c},
            new[]{a+x+c,a+y+b+c,a+y+x+c},
            new[]{a+x+c,a+y+z+b,a+y+z+x},
            new[]{src+x+y,src+z,src+x+y+z},
            new[]{src+x+y,src+z+x+y,src+z+x+y},
            new[]{a+x+b+c,a+y+b+c,a+x+y+b+c},
            new[]{a+pic+b+c,a+"<p><img alt='copy' src='/api/v1/tasks/42/attachments/5'></p>"+b+c,a+pic+b+c},
        }) {
            Require(SameProgressEditorContent(MergeOutstandingHtml(src,check[0],check[1]),check[2]) &&
                SameProgressEditorContent(MergeOutstandingHtml(src,check[1],check[0]),check[2]),"Independent changes were not symmetric: "+String.Join(" | ",check));
        }
        foreach(var check in new[]{
            new[]{src,a+x+c,a+c},new[]{src,a+x+c,""},new[]{a+b,a,b},
            new[]{src,a+x+c,c+a+b},new[]{src,src+x+y,src+y+z},new[]{src,src+x,a+x+b+c},
            new[]{src,a+x+c,a+y+c},new[]{src,a+x+c,a+b+b+c},new[]{src,a+x+c,a+y+z+c},
            new[]{a,"<p><br></p>",a+b},new[]{a+"<p><br></p>"+c,a+"<p><br></p>","<p><br></p>"+c},
        }){
            bool blocked=false;
            try{MergeOutstandingHtml(check[0],check[1],check[2]);}catch(Exception e){blocked=e.Message.Contains("其他窗口");}
            Require(blocked,"Ambiguous deletion, move or overlap was silently merged: "+String.Join(" | ",check));
        }
        Console.WriteLine("PASS independent additions, removals and pictures, stable order for concurrent inserts and exact retry subsets; ambiguous edits conflict.");
        var original=new PendingItem{Id="alarm",Html=a,ReminderAt="2035-08-19T10:00:00Z",RepeatRule="mo"};
        var time=original.Copy();time.ReminderAt="2035-08-19T11:00:00Z";
        var weekdays=original.Copy();weekdays.RepeatRule="mo,we";
        Func<PendingItem,PendingItem,PendingItem> merge=(mine,theirs)=>MergeOutstandingEdits(new List<PendingItem>{original},new List<PendingItem>{mine},new List<PendingItem>{theirs}).Single();
        foreach(var pair in new[]{new[]{time,weekdays},new[]{weekdays,time}}){
            bool blocked=false;try{merge(pair[0],pair[1]);}catch(Exception e){blocked=e.Message.Contains("提醒");}
            Require(blocked,"A time and rule from different authors were combined without approval");
        }
        var zone=original.Copy();zone.ReminderAt="2035-08-19T18:00:00+08:00";zone.NoteHtml=x;
        var accepted=merge(weekdays,zone);
        Require(SameOutstandingReminder(accepted,weekdays) && accepted.NoteHtml==x,"Equivalent time or an unrelated note conflicted");
        zone.RepeatRule=weekdays.RepeatRule;
        Require(merge(weekdays,zone).ReminderAt==zone.ReminderAt,"A repeated save rewrote an equivalent reminder");
        Console.WriteLine("PASS reminder time and recurrence are atomic, including timestamps with equivalent offsets.");
    }
    void OutstandingLegacyIdCases(){
        string body="<h3 "+SharedTypeMarker+">"+SharedHeading+"</h3><ul>"+
            "<li data-priority='4'>Unnamed</li><li data-id='item-0'>Named</li><li data-id='item-0-1'>Reserved</li>"+
            "<li data-id=''>Empty</li><li data-id='item-0' data-reminder='2030-01-02T01:00:00Z'>Duplicate"+
            "<aside data-tasktrace-outstanding-note='true' hidden><ul><li data-id='item-0-2'>Nested</li></ul></aside></li>"+
            "<li data-id='Item-0'>Separate</li></ul>";
        Func<string,SharedList> read=html=>ReadShared(new List<Dictionary<string,object>>{
            new Dictionary<string,object>{{"id",42L},{"comment",html}}
        });
        var mine=read(body);var other=read(body);
        string[] ids={"item-0-2","item-0","item-0-1","item-3","item-4","Item-0"};
        Require(mine.OriginalItems.Select(row=>row.Id).SequenceEqual(ids),"Legacy IDs disagreed with the server before first sync");
        mine.Items[0].Html="Revised";
        mine.Items[4].ReminderAt="2030-01-02T03:00:00Z";
        other.Items[1].Html="Updated named";
        var merged=MergeOutstandingEdits(mine.OriginalItems,mine.Items,other.Items);
        var saved=read(OutstandingListHtml(merged));
        Require(saved.Items.Select(row=>row.Id).SequenceEqual(ids) && saved.Items[0].Priority==4 &&
            saved.Items.Select(row=>row.Html).SequenceEqual(new[]{"Revised","Updated named","Reserved","Empty","Duplicate","Separate"}) &&
            saved.Items[4].NoteHtml.Contains("Nested") && saved.Items.Single(row=>!String.IsNullOrEmpty(row.ReminderAt)).Id=="item-4" &&
            saved.Items[4].ReminderAt=="2030-01-02T03:00:00Z","First save overwrote a legacy row, note or reminder");
        Console.WriteLine("PASS legacy IDs survive independent edits before the first sync, including unnamed, duplicate and nested rows.");
    }
    async Task OutstandingLegacyStateCases(OutstandingImageHandler handler) {
        const string heading="<h3 "+SharedTypeMarker+">"+SharedHeading+"</h3>";
        const string state="<span data-tasktrace-outstanding-state='true' hidden data-done=true data-completed-at='2030-02-03T04:05:06Z' "+
            "data-reminder='2030-02-04T04:05:06Z' data-reminder-repeat='{&quot;weekdays&quot;:[1,3]}' data-progress=65></span>";
        const string nested="<span data-tasktrace-outstanding-state=true data-progress=95></span>";
        const string picture="<p><img alt='A > B' src='/api/v1/tasks/42/attachments/11'></p>";
        const string retained="<img data-tasktrace-src='/api/v2/tasks/42/attachments/12' src='blob:preview'>";
        const string memo="<h3>Note</h3><ul><li data-id=inner>Line 1<br>Line 2"+nested+"<ol><li>Sub</li></ol></li></ul>"+
            "<aside>Aside</aside><p>After"+retained+"</p>";
        const string title="<p>First<br><br>Last</p>"+picture;
        const string row="<li data-id=entry data-priority=3>"+title+state+"<aside data-tasktrace-outstanding-note hidden>"+memo+"</aside></li>";
        Func<string,SharedList> read=html=>ReadShared(new List<Dictionary<string,object>>{
            new Dictionary<string,object>{{"id",30L},{"comment",html}}
        });
        Func<string,string,PendingItem> parse=(attrs,html)=>read(heading+"<ul><li data-id=entry "+attrs+">"+html+"</li></ul>").Items.Single();
        var errors=new List<string>();
        Action<bool,string> check=(ok,label)=>{if(!ok)errors.Add(label);};
        var legacy=read(heading+"<ul>"+row+"</ul>").Items.Single();
        check(legacy.Done && legacy.CompletedAt=="2030-02-03T04:05:06Z" && legacy.Completion==65 && legacy.Priority==3 &&
            legacy.ReminderAt=="2030-02-04T04:05:06Z" && legacy.RepeatRule=="{\"weekdays\":[1,3]}","Legacy state lost");
        check(legacy.Html==title && legacy.NoteHtml==memo && Images(legacy.Html,legacy.NoteHtml).Count==2,"Nested aside truncated or state left in title");
        check(read("<ul>"+row+"</ul>").Items.Single().Id=="entry","Note heading replaced the unheaded parent list");
        check(OutstandingEditorText(title)=="First\r\n\r\nLast" && OutstandingImagesHtml(title)==picture,"Title line breaks or quoted image lost");
        string prepared=await PrepareOutstandingNoteEditorHtml(42,memo+"<p><img src='"+Picture(Color.Green)+"'></p>");
        check(Images(prepared).Count==2 && prepared.Contains("/attachments/12"),"Retained or inline picture lost on note load");
        var grouped=parse("data-done=false data-progress=0",state+"Text");
        check(!grouped.Done && String.IsNullOrEmpty(grouped.CompletedAt) && grouped.Completion==0 && grouped.ReminderAt==legacy.ReminderAt &&
            grouped.RepeatRule==legacy.RepeatRule && grouped.Html=="Text","Explicit reopen or zero progress was ignored");
        foreach(string clear in new[]{"data-reminder=''","data-reminder-repeat=''"}) {
            var cleared=parse(clear,state);
            check(String.IsNullOrEmpty(cleared.ReminderAt) && String.IsNullOrEmpty(cleared.RepeatRule) && cleared.Done && cleared.Completion==65,
                "Cleared reminder group inherited a stale value");
        }
        var explicitDone=parse("data-done=true data-reminder='2035-01-01'",state);
        check(explicitDone.Done && String.IsNullOrEmpty(explicitDone.CompletedAt) && explicitDone.ReminderAt=="2035-01-01" &&
            String.IsNullOrEmpty(explicitDone.RepeatRule) && explicitDone.Completion==65,"Completion time or schedule taken from a stale group");
        var clearedTime=parse("data-completed-at=''",state);
        check(clearedTime.Done && String.IsNullOrEmpty(clearedTime.CompletedAt),"An explicit timestamp clear revived the legacy completion time");
        foreach(string quote in new[]{"'",""}) {
            string large="<img alt='A > B' src="+quote+"data:image/png;base64,"+new string('A',4*1024*1024)+quote+
                " data-tasktrace-src='/api/v2/tasks/42/attachments/12'>";
            var watch=System.Diagnostics.Stopwatch.StartNew();
            Require(ProgressEditorImageKeys(large).Single()=="/api/v2/tasks/42/attachments/12" && OutstandingImagesHtml(large)==large,
                "Large preview lost the retained reference");
            long gallery=watch.ElapsedMilliseconds;
            var loaded=parse("",large+state);
            Require(loaded.Html==large && loaded.Completion==65,"Legacy state lost after a large preview");
            Console.WriteLine("PASS 4 MiB "+(quote==""?"bare":"quoted")+" preview. Gallery and reference in "+gallery+" ms, checklist read in "+(watch.ElapsedMilliseconds-gallery)+" ms.");
        }
        var timestamp=parse("data-completed-at='2035-03-04'",nested+"A"+state);
        check(timestamp.Done && timestamp.CompletedAt=="2035-03-04" && timestamp.Completion==65 && timestamp.Html=="A","Multiple state spans or newer timestamp");
        const string untouched="<p>"+nested+"</p><span title='data-tasktrace-outstanding-state=true'>Body</span>"+
            "<ul><li>"+state+"<aside data-tasktrace-outstanding-note>Subnote</aside></li></ul><!-- "+state+" -->";
        var wrapped=parse("",untouched+"<div><aside data-tasktrace-outstanding-note>"+memo+"</aside></div>");
        check(wrapped.Html==untouched+"<div></div>" && wrapped.NoteHtml==memo,"Nested bullet stole the wrapped parent note");
        var plain=parse("data-completed-at='2035-03-04'",untouched);
        check(!plain.Done && String.IsNullOrEmpty(plain.CompletedAt) && plain.Completion==0 && plain.Html==untouched && plain.NoteHtml=="",
            "Nested or quoted marker promoted to row metadata");
        Require(errors.Count==0,String.Join(" | ",errors));
        Console.WriteLine("PASS direct legacy state, explicit clears, independent completion/progress/schedule and nested notes.");

        const string activity="<!-- team -->\n<p data-tasktrace-comment-type='item-activity' data-item-id=entry>Edited</p>";
        const string review="<section data-tasktrace-review-change=1 hidden>";
        string live=heading+"<ul>"+row+"<li data-id=other>Other</li></ul>";
        foreach(string snapshot in new[]{
            activity+review+"<aside data-tasktrace-outstanding-note=true>Before</aside></section>",
            activity+review+"<h3>"+SharedHeading+"</h3><ul><li data-id=old>Old</li></ul></section>",
            review+live+"</section>",
            "<div>"+activity+review+live+"</section></div>",
            "<p>Edited</p>"+review+live+"</section>",
            activity+review+"<h3>每日进展 · 2030-01-02</h3>"+live+"</section>",
        }){
            var comments=new List<Dictionary<string,object>>{
                new Dictionary<string,object>{{"id",31L},{"comment",snapshot}},
                new Dictionary<string,object>{{"id",30L},{"comment",live}}
            };
            var list=ReadShared(comments);
            check(!IsSharedComment(snapshot) && DailyHistory(comments).Count==0 && list.CommentId==30 && list.Items.Count==2 && list.Items[0].Id=="entry",
                "A newer activity or review snapshot shadowed the checklist");
        }
        check(IsSharedComment("<h3>"+SharedHeading+"</h3><ul><li>Live"+activity+review+"text</section></li></ul>") &&
            IsSharedComment("<ul><li data-id=entry>"+activity+"<aside data-tasktrace-outstanding-note>Memo</aside></li></ul>"),
            "A pasted activity suppressed a genuine list");
        Require(errors.Count==0,String.Join(" | ",errors));
        Console.WriteLine("PASS newer item activities and review snapshots never replace live rows. Pasted activities leave the enclosing list intact.");

        handler.ListHtml=live;
        var shared=ReadShared(await ReadHistory(42));
        shared.Items.RemoveAt(0);
        await WriteShared(42,shared);
        Require(ReadShared(await ReadHistory(42)).Items.Single().Id=="other","Deleting the legacy row retained a nested bullet");
        await UndoForTest();
        var restored=ReadShared(await ReadHistory(42));
        Require(restored.Items.Count==2 && SameOutstandingItem(legacy,restored.Items[0]),"Rereading undo lost the legacy row");
        restored.Items[1].Html="Updated";
        await WriteShared(42,restored);
        var saved=ReadShared(await ReadHistory(42)).Items.First();
        Require(SameOutstandingItem(legacy,saved) && saved.Html==title && saved.NoteHtml==memo && !handler.ListHtml.Contains(state),
            "Saving another row erased legacy fields or changed the restored rich text");
        var stale=ReadShared(await ReadHistory(42));stale.Items.RemoveAt(0);
        handler.ListHtml=heading+"<ul>"+row.Replace("data-progress=65","data-progress=75")+"</ul>";
        bool blocked=false;
        try{await WriteShared(42,stale);}catch(Exception error){blocked=error.Message.Contains("已在其他窗口修改");}
        Require(blocked && handler.ListHtml.Contains("data-progress=75"),"Deleting a concurrently modified legacy row succeeded");
        handler.ListHtml=null;
        Console.WriteLine("PASS delete, simulated undo, reread and guarded save preserve legacy state, nested images and concurrent changes.");
    }
    void OutstandingConcurrencyCases(){
        OutstandingLegacyIdCases();
        OutstandingParagraphCases();
        const string img="<img src='/api/v1/tasks/42/attachments/3'>";
        var basis=new PendingItem{Id="mine",Html="<p>A</p>",NoteHtml="<p>first</p><p>second</p>",Priority=7,Completion=20,RepeatRule="mo"};
        var mine=basis.Copy();mine.Html="<p>B</p>";
        var other=basis.Copy();other.Html+=img;other.NoteHtml+=img;other.Priority=3;other.Completion=70;other.Done=true;other.CompletedAt="2026-12-17";other.RepeatRule="tu";
        Func<PendingItem,PendingItem,PendingItem> merge=(a,b)=>MergeOutstandingEdits(new List<PendingItem>{basis},new List<PendingItem>{a},new List<PendingItem>{b}).Single();
        foreach(var saved in new[]{merge(mine,other),merge(other,mine)}){
            Require(saved.Html=="<p>B</p>"+img && saved.NoteHtml==other.NoteHtml && saved.Done && saved.CompletedAt==other.CompletedAt &&
                saved.Priority==3 && saved.Completion==70 && saved.RepeatRule=="tu","Title edit replaced an independent field or a picture");
        }
        var wrapped=basis.Copy();wrapped.Html+="<p>"+img+"</p>";
        Require(OutstandingEditorText(wrapped.Html)=="A" && OutstandingImagesHtml(wrapped.Html)=="<p>"+img+"</p>" &&
            merge(mine,wrapped).Html=="<p>B</p><p>"+img+"</p>","Native image-only paragraphs were mistaken for a title edit");
        var committed=merge(mine,wrapped);
        Require(SameOutstandingItem(merge(mine,committed),committed) && SameOutstandingItem(merge(wrapped,committed),committed),
            "Retry after committed title/picture merge conflicted or duplicated a field");
        var mineNote=basis.Copy();mineNote.NoteHtml="<p>mine</p><p>second</p>";
        Require(merge(mineNote,other).NoteHtml==mineNote.NoteHtml+img,"Appending an image and editing text conflicted");
        var otherNote=basis.Copy();otherNote.NoteHtml="<p>first</p><p>theirs</p>";
        Require(merge(mineNote,otherNote).NoteHtml=="<p>mine</p><p>theirs</p>","Independent note paragraphs did not merge");
        otherNote.NoteHtml="<p>first"+img+"</p><p>second</p>";
        Require(merge(mineNote,otherNote).NoteHtml=="<p>mine"+img+"</p><p>second</p>","Inline paragraph edge image was lost");
        foreach(string ambiguous in new[]{"<p>other</p><p>second</p>","<p>fi"+img+"rst</p><p>second</p>","<p>second</p><p>first</p>"}){
            otherNote.NoteHtml=ambiguous;bool blocked=false;
            try{merge(mineNote,otherNote);}catch(Exception){blocked=true;}
            Require(blocked,"Ambiguous overlap was silently resolved");
        }
        foreach(bool completion in new[]{true,false}){
            var updated=basis.Copy();if(completion)updated.Completion=80;else updated.RepeatRule="fr";
            bool first=false,second=false;
            try{CheckOutstandingDeletion(basis,updated);}catch(Exception){first=true;}
            try{MergeOutstandingEdits(new List<PendingItem>{basis},new List<PendingItem>(),new List<PendingItem>{updated});}catch(Exception){second=true;}
            Require(first && second,"Deleting a modified completion or repeat rule did not conflict on both reads");
        }
        Console.WriteLine("PASS concurrent titles, pictures, per-paragraph notes, completion, priority, reminders and cautious deletion on both reads.");
        var cached=new OutstandingDraftCache{Text="B",NoteHtml=basis.NoteHtml,Original=basis,Priority=7,Appearance="",OriginalAppearance=""};
        WriteDraftCache("outstanding",42,"mine",cached);
        var restored=ReadDraftCache<OutstandingDraftCache>("outstanding",42,"mine");
        Require(restored!=null && RebaseOutstandingDraft(restored,other,other.NoteHtml,"blue") && restored.Text=="B" &&
            restored.NoteHtml==other.NoteHtml && restored.Priority==3 && restored.Appearance=="blue","Restoring title-only draft replaced a new note image or local setting");
        var noteOnly=new OutstandingDraftCache{Original=basis,Text="A",Priority=7,NoteChanged=true,NoteHtml=mineNote.NoteHtml};
        Require(RebaseOutstandingDraft(noteOnly,mine,mine.NoteHtml,null) && noteOnly.Text=="B" && noteOnly.NoteHtml==mineNote.NoteHtml,"Restoring note-only draft replaced a changed title");
        Require(!RebaseOutstandingDraft(new OutstandingDraftCache{Text="stale"},other,other.NoteHtml,""),"Legacy cache without a baseline overwrote a saved item");
        Require(!RebaseOutstandingDraft(new OutstandingDraftCache{Original=basis,Text="A",Priority=7,NoteChanged=true,NoteHtml=mineNote.NoteHtml},other,other.NoteHtml,null),"Concurrent note edits in a cached draft were ignored");
        Require(!RebaseOutstandingDraft(new OutstandingDraftCache{Original=basis,Text="A",Priority=7,RemoveExistingImages=true},other,other.NoteHtml,null),"Cached picture removal was applied to new pictures");
        Console.WriteLine("PASS persisted outstanding drafts retain live values of unchanged fields and protect stale or overlapping changes.");
    }
    internal async Task OutstandingImageCases(OutstandingImageHandler handler){
        await OutstandingLegacyStateCases(handler);
        OutstandingConcurrencyCases();
        var retryPictures=new List<PastedImage>{new PastedImage{Id=3}};
        string firstUpload=await UploadOutstandingPictures(42,retryPictures);
        Require(firstUpload.Contains("attachments/3") && await UploadOutstandingPictures(42,retryPictures,firstUpload)=="",
            "Retry appended an already committed gallery picture");
        string first=Picture(Color.Red),second=Picture(Color.Blue);
        var rootNode=new TreeNode("任务"){Tag=42L};tasks.Nodes.Add(rootNode);rootNode.Expand();
        var item=new PendingItem{Id="notes",Html="<p>遗留事项正文</p>",NoteHtml="<p>仅在编辑窗可见的备注</p><img src='"+first+"'><img src='"+second+"'>",Priority=7};
        foreach(bool compact in new[]{false,true})foreach(bool flat in new[]{false,true}){
            simpleMode=compact;singleLine.Checked=flat;rootNode.Nodes.Clear();var row=CreateOutstandingNode(42,item,0);rootNode.Nodes.Add(row);rootNode.Expand();await Task.Delay(10);Row(row,2,"Note-only images simple="+compact+" single="+flat);Require(Images(item.Html,item.NoteHtml).Count==2,"Note-only gallery did not contain both pictures");
        }
        Console.WriteLine("PASS note-only image count/link in full, simple, tree and single-line rows; note text remains hidden.");
        foreach(string empty in new[]{null,""," ","<p><br></p>","<p>&nbsp;\u200b</p>","<!-- empty note -->","<!-- <img src='/api/v1/tasks/42/attachments/7'> -->"}) {
            Require(!HasOutstandingNote(empty) && !OutstandingText("<p>正文</p>",empty,url).Contains("(注)"),"Empty note unexpectedly displayed an indicator");
        }
        foreach(string note in new[]{"<p>文字备注</p>","<img src='"+first+"'>","<a href='/api/v1/tasks/42/attachments/7'>附件</a>"}) {
            Require(HasOutstandingNote(note) && OutstandingText("<p>正文</p>",note,url).StartsWith("(注) 正文"),"Text/image/attachment note did not display its prefix");
        }
        Console.WriteLine("PASS note indicators distinguish meaningful text/media from empty editor placeholders.");
        string body="<p>遗留事项正文</p><img src='/api/v1/tasks/42/attachments/1'>",notes="<p>仅在编辑窗可见的备注</p><img src='/api/v2/tasks/42/attachments/2?preview=1&amp;quality=2'><img src='"+first+"'>";
        item.Html=body;item.NoteHtml=notes;var mixed=new SharedList();mixed.Items.Add(item);ApplySimpleOutstanding(rootNode,mixed);Row(rootNode.Nodes[0],3,"Mixed body/note images");Require(Images(body,notes).Count==3,"Mixed gallery lost a body or note picture");
        string repeated="<img src='/api/v2/tasks/42/attachments/1?preview=1'><img src='http://127.0.0.1:3456/api/v1/tasks/42/attachments/1?download=1'><img src='blob:preview' data-tasktrace-src='/api/v2/tasks/42/attachments/1'><img data-src='/api/v1/tasks/42/attachments/1'><img src='"+first+"'>";
        Require(Images(body+"<img src='"+first+"'>",repeated).Count==2,"Duplicate attachment/inline pictures were counted separately across body and note");
        item.NoteHtml=repeated;ApplySimpleOutstanding(rootNode,mixed);Row(rootNode.Nodes[0],2,"Normalized repeated images");
        var displayItem=new PendingItem{Number=1,Priority=7,Html=body,NoteHtml="<img src='https://foreign.invalid/api/v2/tasks/42/attachments/8'><img src='http://127.0.0.1:3456/api/v2/tasks/42/attachments/1'>"};var displayImages=Images(displayItem.Html,displayItem.NoteHtml);string displayText=displayItem.DisplayText(url);Require(displayImages.Count==1 && displayText.Contains("1 张图片") && !displayText.Contains("2 张图片") && !displayText.Contains("3 张图片"),"Outstanding editor list label counted foreign API URLs or repeated same-origin pictures differently from the gallery");
        Console.WriteLine("PASS body+note combined count and gallery, v1/v2/query/same-origin and retained/lazy-source deduplication.");
        string hidden="<!-- <img src='/api/v1/tasks/42/attachments/91'> --><script>var x=\"<img src='/api/v1/tasks/42/attachments/92'>\";</script><style>/* <img src='/api/v1/tasks/42/attachments/93'> */</style><template><img src='/api/v1/tasks/42/attachments/94'></template><textarea><img src='/api/v1/tasks/42/attachments/95'></textarea><section hidden data-tasktrace-review-change='outstanding'><p>old</p><img src='/api/v1/tasks/42/attachments/96'></section>";
        string invalid="<img><img alt='missing'><img src='https://external.invalid/api/v2/tasks/42/attachments/97'><img src='/api/v2/tasks/42/attachments/not-an-id'><img src='data:image/png;base64,!!!'><img src='file:///private.png'>";
        Require(Images(hidden+invalid).Count==0,"Comment, inactive markup, historical snapshot or invalid/external sources appeared as pictures");
        Require(Images(hidden+"<p>当前</p><img src='/api/v1/tasks/42/attachments/3'>"+invalid).Count==1,"Filtering inactive markup also removed a current visible picture");
        string nested="<div data-tasktrace-review-change='outstanding'><div>旧</div><img src='/api/v1/tasks/42/attachments/99'></div><img src='/api/v1/tasks/42/attachments/3'>";var nestedImages=Images(nested);Require(nestedImages.Count==1 && nestedImages[0].Source=="/api/v2/tasks/42/attachments/3","Nested DIV inside a hidden snapshot ended suppression early or swallowed the following visible picture");
        Console.WriteLine("PASS comments, script/style/template/textarea, nested hidden historical snapshots and missing/invalid/foreign image sources excluded.");
        item.Html="<p>遗留事项正文</p>";item.NoteHtml="<p>仅在编辑窗可见的备注</p><img src='"+first+"'><img src='"+second+"'>";ApplySimpleOutstanding(rootNode,mixed);Row(rootNode.Nodes[0],2,"Before note deletion");
        var changed=new SharedList();changed.Items.Add(item.Copy());changed.Items[0].NoteHtml="<p>仅在编辑窗可见的备注</p><img src='"+second+"'>";Require(ApplySimpleOutstanding(rootNode,changed),"Deleting an image was not detected as a row update");Row(rootNode.Nodes[0],1,"After deleting first note image");var leaf=(OutstandingLeaf)rootNode.Nodes[0].Tag;var currentImages=Images(leaf.Html,leaf.NoteHtml);Require(currentImages.Count==1 && currentImages[0].Bytes.SequenceEqual(Convert.FromBase64String(second.Substring(second.IndexOf(',')+1))),"Deleted note image remained in refreshed row gallery");
        changed.Items[0].NoteHtml="<p>仅在编辑窗可见的备注</p>";Require(ApplySimpleOutstanding(rootNode,changed),"Removing the last image was not detected");Row(rootNode.Nodes[0],0,"After deleting last note image");leaf=(OutstandingLeaf)rootNode.Nodes[0].Tag;Require(Images(leaf.Html,leaf.NoteHtml).Count==0,"Last deleted picture remained in row gallery");
        changed.Items[0].NoteHtml="<p><br></p>";Require(ApplySimpleOutstanding(rootNode,changed),"Clearing a note was not detected");Require(!rootNode.Nodes[0].Text.Contains("(注)"),"Clearing a note left its indicator visible");
        var cached=new OutstandingLeaf{Html=body,NoteHtml=notes};Require(OutstandingImageCount(cached)==3,"Initial image summary cache missed pictures");cached.NoteHtml="<p>删除了备注图片</p>";Require(OutstandingImageCount(cached)==1,"In-place note update retained a stale cached image count");cached.Html="<p>遗留事项正文</p>";Require(OutstandingImageCount(cached)==0,"In-place body update retained the last cached image link");
        Require(OutstandingText(body,notes,url).Contains("3 张图片") && !OutstandingText(body,notes,url).Contains("仅在编辑窗可见的备注"),"Shared text summary disagreed with the parsed gallery or exposed note text");
        Console.WriteLine("PASS deleting one/last note image refreshes row count, gallery contents and picture-link visibility, including in-place cached leaf updates.");
        handler.CurrentNote="<p>当前备注</p><img src='/api/v2/tasks/42/attachments/4'>";handler.HistoricalImage="/api/v1/tasks/42/attachments/99";
        using(var gallery=new Form()){var all=await GatherImages(42,null,gallery);Require(all.Count==2 && all.Any(image=>image.Source=="/api/v2/tasks/42/attachments/4") && all.Any(image=>image.Source=="/api/v2/tasks/42/attachments/5"),"Task gallery lost a normal visible comment image or resurrected a deleted picture from older shared records/operation snapshots");var only=await GatherImages(42,handler.CurrentNote,gallery);Require(only.Count==1 && only[0].Source=="/api/v2/tasks/42/attachments/4","Scoped outstanding gallery disagreed with the current task gallery");handler.CurrentNote="<p>所有图片已删除</p>";all=await GatherImages(42,null,gallery);Require(all.Count==1 && all[0].Source=="/api/v2/tasks/42/attachments/5","Task gallery retained a deleted note image or lost the ordinary visible comment image");}
        Console.WriteLine("PASS current shared-list and ordinary visible comment images in task/scoped gallery; deleted images in older shared lists and operation snapshots do not reappear.");
    }
    internal sealed class OutstandingImageHandler:HttpMessageHandler {
        internal string CurrentNote,HistoricalImage,ListHtml;
        string undoHtml;
        protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request,CancellationToken cancellation){
            object value;string path=request.RequestUri.AbsolutePath;
            var serializer=new System.Web.Script.Serialization.JavaScriptSerializer();
            if(path.EndsWith("/attachments/12"))return new HttpResponseMessage(HttpStatusCode.OK){Content=new ByteArrayContent(Convert.FromBase64String(Picture(Color.Red).Split(',')[1]))};
            if(path.EndsWith("/tasktrace/undo")){
                if(request.Method==HttpMethod.Post){ListHtml=undoHtml;undoHtml=null;}
                value=new{id=undoHtml==null?0:1,label="Fixture"};
            }else if(ListHtml!=null && request.Method==HttpMethod.Put && path.EndsWith("/comments/30")){
                Require(request.Headers.GetValues("X-TaskTrace-Comment-SHA256").Single()==CommentDigest(ListHtml) &&
                    request.Headers.Contains("X-TaskTrace-Undo"),"Unguarded legacy checklist write");
                undoHtml=ListHtml;
                ListHtml=(string)serializer.Deserialize<Dictionary<string,object>>(await request.Content.ReadAsStringAsync())["comment"];
                value=new{id=30,comment=ListHtml};
            }else if(ListHtml!=null && path.EndsWith("/comments"))value=new{items=new[]{new{id=30,comment=ListHtml}},total_pages=1};
            else if(path.EndsWith("/comments")){
                string heading="<h3 "+SharedTypeMarker+">"+SharedHeading+"</h3><ul><li data-id='current'>遗留事项正文<aside data-tasktrace-outstanding-note='true' hidden>";
                value=new{items=new object[]{new{id=30,comment=heading+CurrentNote+"</aside></li></ul>"},new{id=20,comment=heading.Replace(SharedHeading,"Renamed")+"<img src='"+HistoricalImage+"'></aside></li></ul>"},
                    new{id=32,comment="<p data-tasktrace-comment-type='item-activity'><img src='"+HistoricalImage+"'></p>"},new{id=15,comment="<p>普通可见评论图片</p><img src='/api/v1/tasks/42/attachments/5'>"},new{id=10,comment="<p>遗留事项操作记录</p><section data-tasktrace-review-change='outstanding' hidden><img src='"+HistoricalImage+"'></section>"}},total_pages=1};
            }else if(path.EndsWith("/tasks/42"))value=new{id=42,title="隔离任务",description="",project_id=1,related_tasks=new Dictionary<string,object>()};
            else throw new Exception("Unexpected request: "+request.RequestUri);
            return new HttpResponseMessage(HttpStatusCode.OK){Content=new StringContent(serializer.Serialize(value),Encoding.UTF8,"application/json")};
        }
    }
}
static class FloatingOutstandingImageTests {
    [STAThread]static int Main(string[] args){Console.OutputEncoding=Encoding.UTF8;Application.EnableVisualStyles();int code=0;var handler=new FloatingWindow.OutstandingImageHandler();using(var host=new FloatingWindow(args[0],handler)){host.Shown+=async delegate{try{await host.OutstandingImageCases(handler);}catch(Exception error){code=1;Console.Error.WriteLine(error);}finally{host.Close();}};Application.Run(host);}return code;}
}
"@
$harness=Join-Path $testRoot 'FloatingOutstandingImageTests.cs'
[IO.File]::WriteAllText($harness,$source,[Text.UTF8Encoding]::new($true))
$compiler=Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
$binary=Join-Path $testRoot 'FloatingOutstandingImageTests.exe'
$sources=@(Get-ChildItem -LiteralPath $PSScriptRoot -Filter 'Floating*.cs' | ForEach-Object FullName)
& $compiler /nologo /target:exe /platform:x64 /optimize+ /main:FloatingOutstandingImageTests /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Net.Http.dll /reference:System.Web.Extensions.dll ('/out:'+$binary) @sources $harness
if($LASTEXITCODE -ne 0){throw 'Outstanding image test compilation failed.'}
$stdout=Join-Path $testRoot 'results.txt';$stderr=Join-Path $testRoot 'errors.txt'
$process=Start-Process -FilePath $binary -ArgumentList ('"'+$testRoot+'"') -WindowStyle Hidden -PassThru -RedirectStandardOutput $stdout -RedirectStandardError $stderr
if(!$process.WaitForExit(30000)){$process.Kill();throw ('Outstanding image tests timed out: '+$testRoot)}
$process.WaitForExit();$process.Refresh()
Get-Content -LiteralPath $stdout -Encoding UTF8
if((Get-Item -LiteralPath $stderr).Length -gt 0){Get-Content -LiteralPath $stderr -Encoding UTF8;throw ('Outstanding image tests failed: '+$testRoot)}
if($process.ExitCode){throw ('Outstanding image tests failed: '+$process.ExitCode+'; '+$testRoot)}
Write-Output ('Results: '+$testRoot)
