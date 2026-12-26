param(
    [string]$OutputDirectory = '.local-build/floating-progress-save-tests',
    [switch]$VerifyPreviousGetter
)
$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path $PSScriptRoot -Parent
$testRoot = [IO.Path]::GetFullPath((Join-Path $repoRoot $OutputDirectory))
$expectedRoot = [IO.Path]::GetFullPath((Join-Path $repoRoot '.local-build')).TrimEnd('\') + '\'
if (!$testRoot.StartsWith($expectedRoot, [StringComparison]::OrdinalIgnoreCase)) { throw 'Progress-save test output must remain inside .local-build.' }
$testRoot = Join-Path $testRoot ([Guid]::NewGuid().ToString('N'))
[void][IO.Directory]::CreateDirectory($testRoot)
# Only the test partial constructor is used: no app startup, session, tray, watcher,
# user database, system clipboard or real network. A private handler rejects all
# unexpected HTTP requests. Test-local copied sources hide child forms before Show;
# the actual EditProgress, HTML editor, Save button, API and save logic are unchanged.
$source = @'
using System;
using System.Collections.Generic;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Net;
using System.Net.Http;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows.Forms;

sealed class ProgressSaveHttp : HttpMessageHandler {
    readonly JavaScriptSerializer json = new JavaScriptSerializer { MaxJsonLength=8388608 };
    readonly Dictionary<long,List<Dictionary<string,object>>> comments = new Dictionary<long,List<Dictionary<string,object>>>();
    long sequence=100;
    readonly Dictionary<long,byte[]> attachments=new Dictionary<long,byte[]>();
    internal int AttachmentWrites;
    internal bool LoseImageReply;
    internal string LastImageName;
    internal int DailyAttempts,DailyWrites,DailyPosts,DailyPuts,HistoryReads;
    internal bool FailNextProgress,FailNextOutstanding,FailNextAttachment;
    internal int OutstandingWrites,PriorityAttempts,CancelledWrites,OutstandingTransientFailures;
    internal bool LoseNextOutstandingReply,FailRecheckAfterLostReply;
    internal Action<Dictionary<string,object>> AfterOutstandingCommit;
    internal string OutstandingResponse;
    internal Action AfterOutstandingRead;
    internal bool RejectStaleRetry;
    internal Action StorePriority;
    internal bool HangNextWrite,FailNextHistory,FailHistoryAfterNextDailyWrite,LoseNextDailyReply,CancelHistoryAfterNextDailyWrite,HangNextHistory;
    internal Action<Dictionary<string,object>> AfterLostDailyReply;
    internal int OfflineAttempts;
    internal bool ShareOffline;
    internal bool BusyNextProgress,BusyNextImage,ExpireNextImage,FailNextDownload;
    internal int DownloadAttempts,TaskReads;
    internal bool ExpireDownload,BusyDownload;
    internal string SimultaneousList;
    internal string ChildTitle="子任务原名",TaskDescription="<p>原始描述</p>",PeerText;
    internal int TextAttempts,TextWrites;
    internal readonly List<Dictionary<string,object>> NewChildren=new List<Dictionary<string,object>>();
    internal readonly List<string> ChildRequestKeys=new List<string>();
    internal bool RejectText,LoseTextReply;
    internal bool ExpireList;
    internal int GuardedPuts;
    internal TaskCompletionSource<bool> HeldDownload;
    internal int AttachmentAttempts,FailAttachmentAttempt,Renewals;
    internal TaskCompletionSource<bool> HeldHistory;
    internal const string AttachmentFailure = "fixture: attachment could not be written";
    internal const string Failure = "fixture write denied: progress remains editable";
    internal List<Dictionary<string,object>> Notes(long id) {
        List<Dictionary<string,object>> values;
        if(!comments.TryGetValue(id,out values)){values=new List<Dictionary<string,object>>();comments.Add(id,values);}
        return values;
    }
    internal void Seed(long taskId,string html) {Notes(taskId).Add(Note(++sequence,html));}
    internal void SeedAttachment(long id,byte[] bytes) {attachments[id]=bytes;}
    Dictionary<string,object> Note(long id,string html) {
        return new Dictionary<string,object>{{"id",id},{"comment",html},{"created",DateTime.UtcNow.AddSeconds(id).ToString("o")},
            {"author",new Dictionary<string,object>{{"username",Environment.UserName}}}};
    }
    HttpResponseMessage Reply(object value,HttpStatusCode status=HttpStatusCode.OK) {
        return new HttpResponseMessage(status) { Content=new StringContent(json.Serialize(value),Encoding.UTF8,"application/json") };
    }
    protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request,CancellationToken cancellation) {
        string path=request.RequestUri.AbsolutePath,method=request.Method.Method;
        if(path=="/api/v2/oauth/token" && method=="POST"){Renewals++;return Reply(new{access_token="test.jwt.token",refresh_token="new-refresh-token"});}
        if(path=="/api/v2/tasktrace/team" && method=="GET")return Reply(new {enabled=true,username=Environment.UserName,
            bindings=new[]{new{root_task_id=43,task_ids=new[]{43,56,67,69,70,71,84,90,91,92,93},owner=Environment.UserName}}});
        if(path=="/api/v2/tasktrace/undo" && method=="GET")return Reply(new {id=0,label=""});
        if(path=="/api/v2/projects" && method=="GET")return Reply(new {items=new object[0],total=0});
        if(path=="/api/v2/tasktrace/tasks/44/priority" && method=="PUT") {
            PriorityAttempts++;
            if(StorePriority!=null) {
                var apply=StorePriority;StorePriority=null;apply();
                throw new HttpRequestException("fixture: lost priority reply");
            }
            return Reply(new {message="fixture: secondary priority update failed"},HttpStatusCode.Forbidden);
        }
        if(path=="/api/v2/projects/1/tasks" && method=="POST") {
            NewChildren.Add(json.Deserialize<Dictionary<string,object>>(await request.Content.ReadAsStringAsync()));
            ChildRequestKeys.Add(request.Headers.GetValues("Idempotency-Key").Single());
            if(NewChildren.Count<=2)return Reply(new{detail="fixture: cannot create yet"},HttpStatusCode.Forbidden);
            return Reply(new{id=1000+NewChildren.Count},HttpStatusCode.Created);
        }
        var parts=path.Split('/');
        if(parts.Length<5 || parts[1]!="api" || parts[2]!="v2" || parts[3]!="tasks")
            throw new InvalidOperationException("Unexpected fake API route: "+method+" "+path);
        long taskId;
        if(!Int64.TryParse(parts[4],out taskId))throw new InvalidOperationException("Unexpected task id");
        if(taskId==82 && parts.Length==5 && method=="GET")
            return Reply(new{id=82,title="父任务验收",project_id=1,related_tasks=new{subtask=new[]{new{id=83,title=ChildTitle,done=false}}}});
        if((taskId==81 || taskId==83) && parts.Length==5) {
            if(method=="GET")return Reply(new{id=taskId,title=taskId==83?ChildTitle:"Progress save fixture 81",description=TaskDescription});
            string field=taskId==81?"/description":"/title";
            if(method!="PATCH" || request.Content.Headers.ContentType.MediaType!="application/json-patch+json")
                throw new Exception("Task field used an unguarded write");
            var patch=json.Deserialize<Dictionary<string,object>[]>(await request.Content.ReadAsStringAsync());
            if(patch.Length!=2 || (string)patch[0]["op"]!="test" || (string)patch[1]["op"]!="replace" ||
                patch.Any(op=>(string)op["path"]!=field))throw new Exception("Task update was not isolated to "+field);
            TextAttempts++;
            string target=(string)patch[1]["value"];
            if(PeerText!=null) {
                string peer=PeerText=="same"?target:PeerText;PeerText=null;
                if(taskId==81)TaskDescription=peer;else ChildTitle=peer;
            }
            if((string)patch[0]["value"]!=(taskId==81?TaskDescription:ChildTitle))
                return Reply(new{detail="test failed"},(HttpStatusCode)422);
            if(RejectText){RejectText=false;return Reply(new{detail="validation failed"},(HttpStatusCode)422);}
            if(taskId==81)TaskDescription=target;else ChildTitle=target;
            TextWrites++;
            if(LoseTextReply){LoseTextReply=false;throw new HttpRequestException("fixture: lost task response");}
            return Reply(new{id=taskId,title=ChildTitle,description=TaskDescription});
        }
        if(parts.Length==5 && method=="GET"){TaskReads++;return Reply(new {id=taskId,title="Progress save fixture "+taskId,description=""});}
        if(parts.Length==6 && parts[5]=="attachments" && method=="POST") {
            AttachmentAttempts++;
            if(ExpireNextImage){ExpireNextImage=false;return Reply(new{detail="expired"},HttpStatusCode.Unauthorized);}
            if(BusyNextImage){BusyNextImage=false;return Reply(new{detail="database is busy"},HttpStatusCode.ServiceUnavailable);}
            if(FailNextAttachment || AttachmentAttempts==FailAttachmentAttempt){FailNextAttachment=false;return Reply(new {success=(object)null,errors=new[]{new {message=AttachmentFailure}}},HttpStatusCode.Created);}
            var multipart=(MultipartFormDataContent)request.Content;
            long attachmentId=++sequence;
            attachments[attachmentId]=await multipart.First().ReadAsByteArrayAsync();
            AttachmentWrites++;
            LastImageName=multipart.First().Headers.ContentDisposition.FileName.Trim('"');
            if(LoseImageReply){LoseImageReply=false;throw new HttpRequestException("fixture: lost upload reply");}
            return Reply(new {success=new[]{new {id=attachmentId}},errors=new object[0]});
        }
        if(parts.Length==7 && parts[5]=="attachments" && method=="GET") {
            DownloadAttempts++;
            if(ExpireDownload){ExpireDownload=false;return Reply(new{detail="expired"},HttpStatusCode.Unauthorized);}
            if(BusyDownload){BusyDownload=false;return Reply(new{detail="temporary"},HttpStatusCode.ServiceUnavailable);}
            if(FailNextDownload){FailNextDownload=false;return Reply(new{detail="fixture image offline"},HttpStatusCode.NotFound);}
            var held=HeldDownload;
            if(held!=null){HeldDownload=null;await held.Task;}
            return new HttpResponseMessage(HttpStatusCode.OK) {Content=new ByteArrayContent(attachments[Int64.Parse(parts[6])])};
        }
        if(parts.Length>=6 && parts[5]=="comments") {
            if(method=="GET") {
                HistoryReads++;
                if(FailRecheckAfterLostReply && !LoseNextOutstandingReply) {
                    FailRecheckAfterLostReply=false;
                    return Reply(new {detail="fixture: recheck unavailable"},HttpStatusCode.Forbidden);
                }
                if(HangNextHistory){HangNextHistory=false;await Task.Delay(Timeout.Infinite,cancellation);}
                if(FailNextHistory){FailNextHistory=false;throw new HttpRequestException("fixture: history refresh failed");}
                var gate=HeldHistory;
                if(gate!=null){HeldHistory=null;await gate.Task;}
                var history=Reply(new {items=Notes(taskId).OrderByDescending(note=>Convert.ToInt64(note["id"])).ToArray(),total_pages=1});
                var afterRead=AfterOutstandingRead;AfterOutstandingRead=null;
                if(afterRead!=null)afterRead();
                return history;
            }
            if(method=="POST" || method=="PUT") {
                if(HangNextWrite){HangNextWrite=false;try{await Task.Delay(Timeout.Infinite,cancellation);}catch(OperationCanceledException){CancelledWrites++;throw;}}
                var payload=json.Deserialize<Dictionary<string,object>>(await request.Content.ReadAsStringAsync());
                string html=Convert.ToString(payload["comment"]);
                if(ShareOffline) {
                    OfflineAttempts++;
                    return Reply(new {code=5033,detail="teamData offline"},HttpStatusCode.ServiceUnavailable);
                }
                bool daily=html.Contains("每日进展");
                if(daily) {
                    DailyAttempts++;
                    if(BusyNextProgress){BusyNextProgress=false;return Reply(new{detail="database is busy"},HttpStatusCode.ServiceUnavailable);}
                    if(FailNextProgress){FailNextProgress=false;return Reply(new {message=Failure},HttpStatusCode.Forbidden);}
                }
                bool outstanding=(taskId==44 || taskId==48) && html.StartsWith("<h3 data-tasktrace-comment-type=\"outstanding\">",StringComparison.Ordinal);
                if(outstanding && RejectStaleRetry) {
                    RejectStaleRetry=false;
                    return Reply(new{code=4097,detail="first write committed before retry"},HttpStatusCode.Conflict);
                }
                if(outstanding && OutstandingTransientFailures>0) {
                    OutstandingTransientFailures--;
                    return Reply(new {detail="unexpected error occurred"},HttpStatusCode.InternalServerError);
                }
                if(outstanding && FailNextOutstanding) {
                    FailNextOutstanding=false;
                    return Reply(new {message="fixture: outstanding content write failed"},HttpStatusCode.Forbidden);
                }
                if(daily && ((taskId==65 && method=="PUT") || taskId==67 || taskId==68 || taskId==69 || taskId==92)) {
                    var current=Notes(taskId).LastOrDefault();
                    var original=current==null?"":Convert.ToString(current["comment"]);
                    string digest;
                    using(var hash=System.Security.Cryptography.SHA256.Create())
                        digest=BitConverter.ToString(hash.ComputeHash(Encoding.UTF8.GetBytes(original))).Replace("-","").ToLowerInvariant();
                    if(!request.Headers.Contains("X-TaskTrace-Comment-SHA256"))throw new Exception("Missing daily progress write precondition");
                    if(request.Headers.GetValues("X-TaskTrace-Comment-SHA256").Single()!=digest)
                        return Reply(new{code=4098,detail="fixture: daily content changed"},HttpStatusCode.Conflict);
                }
                if(taskId==64 && !daily) {
                    if(method=="PUT"){
                        var previous=Convert.ToString(Notes(taskId).Single()["comment"]);
                        string digest;
                        using(var hash=System.Security.Cryptography.SHA256.Create())
                            digest=BitConverter.ToString(hash.ComputeHash(Encoding.UTF8.GetBytes(previous))).Replace("-","").ToLowerInvariant();
                        if(!request.Headers.Contains("X-TaskTrace-Comment-SHA256") || request.Headers.GetValues("X-TaskTrace-Comment-SHA256").Single()!=digest)
                            throw new Exception("The PUT did not guard the exact observed HTML");
                        GuardedPuts++;
                        if(ExpireList){ExpireList=false;return Reply(new{detail="expired"},HttpStatusCode.Unauthorized);}
                    }
                    if(SimultaneousList!=null) {
                        if(method=="POST")Seed(taskId,SimultaneousList);else Notes(taskId).Single()["comment"]=SimultaneousList;
                        SimultaneousList=null;
                        return Reply(new{code=4097,detail="another window committed first"},HttpStatusCode.Conflict);
                    }
                }
                if(daily && method=="POST") {
                    string marker=System.Text.RegularExpressions.Regex.Match(html,"<!--tasktrace-team:[A-Za-z0-9_-]+-->").Value;
                    var previous=marker==""?null:Notes(taskId).FirstOrDefault(note=>Convert.ToString(note["comment"]).Contains(marker));
                    if(previous!=null)return Reply(previous);
                }
                Dictionary<string,object> saved;
                if(method=="PUT") {
                    long id=Int64.Parse(parts[6]);
                    saved=Notes(taskId).Single(note=>Convert.ToInt64(note["id"])==id);saved["comment"]=html;
                } else {saved=Note(++sequence,html);Notes(taskId).Add(saved);}
                if(daily){DailyWrites++;if(method=="POST")DailyPosts++;else DailyPuts++;}
                if(outstanding)OutstandingWrites++;
                if(outstanding && OutstandingResponse!=null) {
                    var response=OutstandingResponse;OutstandingResponse=null;
                    var after=AfterOutstandingCommit;AfterOutstandingCommit=null;
                    if(after!=null)after(saved);
                    if(response=="lost")throw new HttpRequestException("fixture: lost checklist response");
                    if(response=="timeout")throw new TimeoutException("fixture: late server commit");
                    return new HttpResponseMessage(HttpStatusCode.OK){Content=new StringContent(response,Encoding.UTF8,"application/json")};
                }
                if(outstanding && LoseNextOutstandingReply) {
                    LoseNextOutstandingReply=false;
                    return Reply(new {detail="unexpected error occurred"},HttpStatusCode.InternalServerError);
                }
                if(daily && CancelHistoryAfterNextDailyWrite){CancelHistoryAfterNextDailyWrite=false;HangNextHistory=true;}
                if(daily && FailHistoryAfterNextDailyWrite){FailHistoryAfterNextDailyWrite=false;FailNextHistory=true;}
                if(daily && LoseNextDailyReply){
                    LoseNextDailyReply=false;
                    var after=AfterLostDailyReply;AfterLostDailyReply=null;
                    if(after!=null)after(saved);
                    throw new HttpRequestException("fixture: saved response was interrupted");
                }
                return Reply(saved);
            }
        }
        throw new InvalidOperationException("Unexpected fake API route: "+method+" "+path);
    }
}

internal sealed partial class FloatingWindow {
    Action<List<PastedImage>> replaceDraftPictures;
    FloatingWindow(string isolatedDirectory,ProgressSaveHttp fake) {
        root=data=isolatedDirectory;url="http://127.0.0.1:1";selfTest=true;
        http.Dispose();http=new HttpClient(fake);token="isolated-test-token";autoSaveEnabled=false;
        Text="Isolated progress-save owner";Font=SystemFonts.MessageBoxFont;Icon=SystemIcons.Application;
        Opacity=0;TopMost=false;ShowInTaskbar=false;StartPosition=FormStartPosition.Manual;
        Bounds=new Rectangle(-20000,-20000,420,580);
    }
    protected override bool ShowWithoutActivation {get{return true;}}
    protected override CreateParams CreateParams {get{var value=base.CreateParams;value.ExStyle|=0x08000000;return value;}}
    sealed class SaveUi {
        internal Form Dialog;
        internal ProgressHtmlEditor Editor;
        internal ProgressDatePicker Day;
        internal Button Save;
        internal Label Feedback;
        internal Task Lifetime;
    }
    static IEnumerable<Control> SaveControls(Control parent) {
        foreach(Control child in parent.Controls){yield return child;foreach(var nested in SaveControls(child))yield return nested;}
    }
    static void SaveCheck(bool valid,string message){if(!valid)throw new Exception(message);}
    static async Task SaveUntil(Func<bool> condition,string message,int milliseconds=5000) {
        int elapsed=0;
        while(!condition() && elapsed<milliseconds){await Task.Delay(20);elapsed+=20;}
        SaveCheck(condition(),message);
    }
    async Task<SaveUi> OpenSaveUi(long taskId) {
        var lifetime=EditProgress(taskId,"unused fixture title");
        Form dialog=null;
        await SaveUntil(()=> {
            dialog=Application.OpenForms.Cast<Form>().FirstOrDefault(form=>form.Text=="每日进展 · Progress save fixture "+taskId);
            return dialog!=null;
        },"Actual progress dialog did not open");
        var controls=SaveControls(dialog).ToList();
        var editor=controls.OfType<ProgressHtmlEditor>().Single(control=>control.AccessibleName!=null && control.AccessibleName.StartsWith("当天进展与更正"));
        var save=controls.OfType<Button>().Single(control=>control.Text.StartsWith("保存当天进展"));
        var day=controls.OfType<ProgressDatePicker>().Single();
        var feedback=controls.OfType<Label>().Single(label=>label.Parent is TableLayoutPanel && label.Dock==DockStyle.Fill && label.Parent.Controls.IndexOf(label)>=0 && ((TableLayoutPanel)label.Parent).GetRow(label)==8);
        var browser=(WebBrowser)editor.Controls[0];
        await SaveUntil(()=>browser.Document!=null && browser.Document.GetElementById("progress-editor")!=null,"Actual HTML editor did not become ready");
        await Task.Delay(60);
        SaveCheck(dialog.Opacity==0 && !dialog.ShowInTaskbar,"Test instrumentation did not keep child dialog hidden");
        return new SaveUi{Dialog=dialog,Editor=editor,Save=save,Day=day,Feedback=feedback,Lifetime=lifetime};
    }
    static async Task<Form> OpenPopout(Form owner) {
        SaveControls(owner).OfType<Button>().First(button=>button.Text=="窗口展示").PerformClick();
        Form popup=null;
        await SaveUntil(()=> {
            popup=owner.OwnedForms.FirstOrDefault(form=>SaveControls(form).OfType<ProgressHtmlEditor>().Any());
            return popup!=null;
        },"Window-display button did not open an owned editor");
        var mirror=SaveControls(popup).OfType<ProgressHtmlEditor>().Single();
        var browser=(WebBrowser)mirror.Controls[0];
        await SaveUntil(()=>browser.Document!=null && browser.Document.GetElementById("progress-editor")!=null,"Detached editor was not ready");
        SaveCheck(!popup.Modal && owner.Enabled,"Detached editor blocked the original window");
        return popup;
    }

    async Task TestProgressPopout(ProgressSaveHttp fake) {
        SaveUi ui=null,other=null;Exception failure=null;
        try {
            ui=await OpenSaveUi(45);
            var clipboard=new TaskCompletionSource<string>();
            ((ProgressHtmlEditorBridge)((WebBrowser)ui.Editor.Controls[0]).ObjectForScripting).ReadClipboardHtmlAsync=()=>clipboard.Task;
            int baselineVersion=ui.Editor.ChangeVersion;
            var popup=await OpenPopout(ui.Dialog);
            var mirror=SaveControls(popup).OfType<ProgressHtmlEditor>().Single();
            var browser=(ProgressEditorBrowser)mirror.Controls[0];
            SaveControls(ui.Dialog).OfType<Button>().Single(button=>button.Text=="窗口展示").PerformClick();
            SaveCheck(ui.Dialog.OwnedForms.Length==1 && ui.Save.Enabled && ui.Editor.ChangeVersion==baselineVersion,
                "Opening or activating a popout disabled Save, duplicated the window or dirtied unchanged content");

            var originalBrowser=(WebBrowser)ui.Editor.Controls[0];
            browser.Document.GetElementById("progress-editor").InnerHtml="<p>普通按键实时输入</p>";
            browser.Document.InvokeScript("eval",new object[]{"document.getElementById('progress-editor').fireEvent('onkeyup')"});
            await SaveUntil(()=>originalBrowser.Document.GetElementById("progress-editor").InnerText=="普通按键实时输入",
                "Detached typing without MSHTML input did not update the original within 500 ms",500);
            var typingClock=System.Diagnostics.Stopwatch.StartNew();
            int typingUpdates=0;
            while(typingClock.ElapsedMilliseconds<250) {
                browser.Document.GetElementById("progress-editor").InnerHtml="<p>持续输入 "+(++typingUpdates)+"</p>";
                browser.Document.InvokeScript("eval",new object[]{"document.getElementById('progress-editor').fireEvent('oninput')"});
                await Task.Delay(10);
            }
            SaveCheck(originalBrowser.Document.GetElementById("progress-editor").InnerText.Contains("持续输入"),
                "Continuous typing starved real-time synchronization until typing stopped");
            // Let the last simulated keystroke arrive before independently editing the other
            // hidden control; both directions still have their own 500 ms deadline.
            await SaveUntil(()=>originalBrowser.Document.GetElementById("progress-editor").InnerText=="持续输入 "+typingUpdates,
                "Final continuous input did not reach the original within 500 ms",500);
            originalBrowser.Document.GetElementById("progress-editor").InnerHtml="<p>原窗口实时输入</p>";
            originalBrowser.Document.InvokeScript("eval",new object[]{"document.getElementById('progress-editor').fireEvent('onkeyup')"});
            await SaveUntil(()=>browser.Document.GetElementById("progress-editor").InnerText=="原窗口实时输入",
                "Original typing did not update the detached editor within 500 ms",500);
            Console.WriteLine("PASS linked editor live DOM updates in both directions during native and continuous input.");

            browser.Document.GetElementById("progress-editor").InnerHtml="<p>小窗口立即输入</p>";
            int writes=fake.DailyWrites+1;
            await PressSave(ui,fake,writes,"Original Save missed detached input without an input event");
            SaveCheck(SavedDay(fake,45,DateTime.Today)=="小窗口立即输入","Detached text was not formally saved");
            ui.Editor.SimulateUserHtmlForTest("<p>原窗口修改</p>");
            SaveCheck(Plain(mirror.Html)=="原窗口修改","Original edits did not reach the detached editor");
            SaveControls(popup).OfType<Button>().Single(button=>button.Text=="保存").PerformClick();
            writes++;await SaveUntil(()=>fake.DailyWrites==writes && ui.Save.Enabled,"Detached Save did not reuse original persistence");
            SaveCheck(SavedDay(fake,45,DateTime.Today)=="原窗口修改","Detached Save used different content");

            browser.Document.InvokeScript("eval",new object[]{"var e=document.getElementById('progress-editor'),r=document.createRange(),s=window.getSelection();r.selectNodeContents(e);r.collapse(false);s.removeAllRanges();s.addRange(r);rememberTaskTraceRange()"});
            browser.Document.InvokeScript("eval",new object[]{"pasteTaskTrace({preventDefault:function(){}})"});
            await SaveUntil(()=>ui.Editor.IsPastePending,"Detached async paste was not visible to original Save");
            string picture;
            using(var bitmap=new Bitmap(40,24))
            using(var stream=new MemoryStream()) {
                using(var drawing=Graphics.FromImage(bitmap))drawing.Clear(Color.SteelBlue);
                bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);
                picture="data:image/png;base64,"+Convert.ToBase64String(stream.ToArray());
            }
            clipboard.SetResult("<p>图文前<img src='"+picture+"'>图文后</p>");
            await SaveUntil(()=>!ui.Editor.IsPastePending && ui.Editor.Html.Contains("图文后") && ui.Editor.ImageCount==1,
                "Pasted picture and surrounding text did not synchronize");
            browser.ShortcutForTest(Keys.Control|Keys.Z);
            await SaveUntil(()=>ui.Editor.Html.Contains("原窗口修改") && ui.Editor.ImageCount==0,"Detached paste undo did not synchronize");
            browser.ShortcutForTest(Keys.Control|Keys.Y);
            await SaveUntil(()=>ui.Editor.Html.Contains("图文后") && ui.Editor.ImageCount==1,"Detached paste redo did not synchronize");
            writes=fake.DailyWrites+1;
            await PressSave(ui,fake,writes,"Original Save did not persist a detached pasted image");
            SaveCheck(fake.AttachmentWrites==1 && mirror.ImageCount==1 && mirror.Html.Contains("data-tasktrace-src"),
                "Saving detached media lost its image or failed to reload the saved attachment");
            Console.WriteLine("PASS actual modeless popout, duplicate activation, immediate bidirectional save and async image paste.");

            mirror.SimulateUserHtmlForTest("<p>失败后保留的小窗口内容</p>");
            fake.FailNextProgress=true;
            ui.Save.PerformClick();
            await SaveUntil(()=>!fake.FailNextProgress && ui.Save.Enabled,"Detached save failure did not finish");
            SaveCheck(SaveControls(popup).OfType<Label>().Any(label=>label.Text.Contains(ProgressSaveHttp.Failure)),
                "Detached window did not show the original save failure");
            SaveCheck(Plain(mirror.Html)=="失败后保留的小窗口内容" && ui.Feedback.Text.Contains(ProgressSaveHttp.Failure),
                "A failed original save lost detached changes");
            writes=fake.DailyWrites+1;
            await PressSave(ui,fake,writes,"Retry failed with the detached window open");
            DateTime yesterday=DateTime.Today.AddDays(-1);
            ui.Day.Value=yesterday;
            await SaveUntil(()=>Plain(mirror.Html)=="" && popup.Text.Contains(yesterday.ToString("yyyy-MM-dd")),
                "Detached editor retained the previous date after switching");
            mirror.SimulateUserHtmlForTest("<p>小窗口的昨日记录</p>");
            writes=fake.DailyWrites+1;
            await PressSave(ui,fake,writes,"Detached historical date could not be saved");
            SaveCheck(SavedDay(fake,45,yesterday)=="小窗口的昨日记录" && SavedDay(fake,45,DateTime.Today)=="失败后保留的小窗口内容",
                "Detached editor mixed progress from different dates");

            other=await OpenSaveUi(46);
            var otherPopup=await OpenPopout(other.Dialog);
            var otherEditor=SaveControls(otherPopup).OfType<ProgressHtmlEditor>().Single();
            otherEditor.SimulateUserHtmlForTest("<p>独立任务内容</p>");
            SaveCheck(Plain(ui.Editor.Html)=="小窗口的昨日记录","An unrelated task's popout overwrote the first task");
            await CloseSaveUi(other);
            other=null;
            SaveCheck(otherPopup.IsDisposed && !popup.IsDisposed,"Closing one original affected the wrong popout");
            popup.Close();
            SaveCheck(popup.IsDisposed && !ui.Dialog.IsDisposed && ui.Save.Enabled,"Closing the popout closed or blocked its original");
            popup=await OpenPopout(ui.Dialog);
            await CloseSaveUi(ui);
            ui=null;
            SaveCheck(popup.IsDisposed,"Closing the original left its popout alive");
            Console.WriteLine("PASS failed-save retention, date isolation, independent task windows and owner-close cleanup.");
        } catch(Exception error){failure=error;}
        if(other!=null)await CloseSaveUi(other);
        if(ui!=null)await CloseSaveUi(ui);
        if(failure!=null)throw failure;
    }

    static void SilentProgressEdit(SaveUi ui,string text) {
        var browser=(WebBrowser)ui.Editor.Controls[0];
        // Deliberately do not call SimulateUserHtmlForTest, NotifyChanged or dispatch input.
        // This is the MSHTML missed-event path that the prior getter ignored.
        browser.Document.GetElementById("progress-editor").InnerHtml="<p>"+WebUtility.HtmlEncode(text)+"</p>";
    }
    async Task CloseSaveUi(SaveUi ui) {
        var registration=unsavedUpdateEditors.LastOrDefault();
        if(registration!=null)registration.Discard();
        ui.Dialog.Close();
        await SaveUntil(()=>ui.Lifetime.IsCompleted,"Actual progress dialog did not close");
        await ui.Lifetime;
    }
    static async Task PressSave(SaveUi ui,ProgressSaveHttp fake,int expectedWrites,string label) {
        ui.Save.PerformClick();
        await SaveUntil(()=>fake.DailyWrites>=expectedWrites && ui.Save.Enabled,label);
        SaveCheck(ui.Feedback.Text.Contains("正式保存"),"Actual save button did not report formal persistence: "+ui.Feedback.Text);
    }
    static string SavedDay(ProgressSaveHttp fake,long taskId,DateTime day) {
        var selected=DailyHistory(fake.Notes(taskId)).Where(note=>DayOf(note)==day.ToString("yyyy-MM-dd")).ToList();
        SaveCheck(selected.Count==1,"Expected one current progress record for "+taskId+" "+day.ToString("yyyy-MM-dd")+", got "+selected.Count);
        return Plain(ProgressBody((string)selected[0]["comment"],taskId));
    }
    internal async Task TestProgressSaveButtons(ProgressSaveHttp fake,bool previousGetter) {
        SaveUi active=null;Exception testFailure=null;
        try {
            active=await OpenSaveUi(42);
            int unchanged=fake.DailyAttempts;active.Save.PerformClick();await Task.Delay(60);
            SaveCheck(fake.DailyAttempts==unchanged,"Opening an unchanged blank date posted progress");
            SilentProgressEdit(active,"新填写的每日进展");
            await PressSave(active,fake,1,"MISSED_EVENT_SAVE_NOT_SENT: changed DOM was not sent by the actual Save button");
            SaveCheck(SavedDay(fake,42,DateTime.Today)=="新填写的每日进展","First button save did not persist entered text");
            SaveCheck(fake.DailyPosts==1 && fake.DailyPuts==0,"First button save used wrong persistence method");
            Console.WriteLine("PASS actual EditProgress Save button persists DOM changes with no input event.");
            if(previousGetter)throw new Exception("Previous getter unexpectedly saved the missed-event input");

            await CloseSaveUi(active);active=null;active=await OpenSaveUi(42);
            SaveCheck(Plain(active.Editor.Html)=="新填写的每日进展","Reopening did not show saved progress");
            unchanged=fake.DailyAttempts;active.Save.PerformClick();await Task.Delay(60);
            SaveCheck(fake.DailyAttempts==unchanged,"Unchanged reopened progress posted another comment");
            SilentProgressEdit(active,"同日第二次修改");
            await PressSave(active,fake,2,"Same-day button edit did not persist");
            SaveCheck(SavedDay(fake,42,DateTime.Today)=="同日第二次修改" && fake.DailyPosts==1 && fake.DailyPuts==1,
                "Same-day edit created a duplicate or failed to update the existing comment");
            Console.WriteLine("PASS reopen persisted content; unchanged save is a no-op; same-day edit updates one record.");

            fake.FailNextProgress=true;SilentProgressEdit(active,"失败后保留的输入");int beforeFailure=fake.DailyAttempts;
            active.Save.PerformClick();
            await SaveUntil(()=>fake.DailyAttempts==beforeFailure+1 && active.Save.Enabled,"Denied save did not complete");
            SaveCheck(active.Feedback.Text.Contains(ProgressSaveHttp.Failure),"API denial detail was hidden: "+active.Feedback.Text);
            SaveCheck(Plain(active.Editor.Html)=="失败后保留的输入" && fake.DailyWrites==2,"Denied save lost editor content or changed persisted data");
            SaveCheck(SavedDay(fake,42,DateTime.Today)=="同日第二次修改","Denied save changed backend state");
            await PressSave(active,fake,3,"Permission retry did not persist retained input");
            SaveCheck(SavedDay(fake,42,DateTime.Today)=="失败后保留的输入","Retry saved the wrong content");
            Console.WriteLine("PASS concrete API failure remains visible; input stays editable and retries successfully.");

            var loading=new TaskCompletionSource<bool>();fake.HeldHistory=loading;int beforeSwitch=fake.DailyAttempts,reads=fake.HistoryReads;
            DateTime yesterday=DateTime.Today.AddDays(-1);active.Day.Value=yesterday;
            await SaveUntil(()=>fake.HistoryReads>reads,"Date-switch history read was not intercepted");
            active.Save.PerformClick();await Task.Delay(50);
            SaveCheck(fake.DailyAttempts==beforeSwitch,"Save during date loading submitted old text under the new date");
            loading.SetResult(true);
            await SaveUntil(()=>active.Feedback.Text.Contains("请先填写当天进展") && active.Save.Enabled,"New date failed to finish loading");
            SaveCheck(Plain(active.Editor.Html)=="","Old-day editor content remained after switching to a blank date");
            SilentProgressEdit(active,"昨日独立的进展");
            await PressSave(active,fake,4,"New-day save failed after loading");
            SaveCheck(SavedDay(fake,42,yesterday)=="昨日独立的进展" && SavedDay(fake,42,DateTime.Today)=="失败后保留的输入","Date switch mixed old and new content");
            active.Day.Value=DateTime.Today;
            await SaveUntil(()=>Plain(active.Editor.Html)=="失败后保留的输入","Switching back did not restore the saved original date");
            SilentProgressEdit(active,"暂未保存的原日期草稿");
            loading=new TaskCompletionSource<bool>();fake.HeldHistory=loading;reads=fake.HistoryReads;beforeSwitch=fake.DailyAttempts;
            active.Day.Value=yesterday;
            await SaveUntil(()=>fake.HistoryReads>reads,"Failed date-switch fixture did not reach history");
            active.Save.PerformClick();
            loading.SetException(new HttpRequestException("fixture: requested day unavailable"));
            await SaveUntil(()=>active.Save.Enabled && active.Day.Value.Date==DateTime.Today,"Failed date-switch did not restore the original date");
            SaveCheck(fake.DailyAttempts==beforeSwitch && Plain(active.Editor.Html)=="暂未保存的原日期草稿",
                "Queued save committed to the old date after the requested one could not load");
            Console.WriteLine("PASS Save is guarded during asynchronous date loading; both dates retain separate records.");

            await CloseSaveUi(active);active=null;
            fake.Seed(43,"<h3>每日进展 · "+DateTime.Today.ToString("yyyy-MM-dd")+"</h3><p>协作原进展</p>"+FloatingTeamMarkerHtml("seed-own-progress",Environment.UserName));
            active=await OpenSaveUi(43);SaveCheck(Plain(active.Editor.Html)=="协作原进展","Collaborative marker progress did not load");
            SilentProgressEdit(active,"协作窗口中新填写的进展");
            await PressSave(active,fake,5,"Collaborative Save button did not persist the changed DOM");
            SaveCheck(SavedDay(fake,43,DateTime.Today)=="协作窗口中新填写的进展","Collaborative current progress did not reflect the button save");
            await CloseSaveUi(active);active=null;active=await OpenSaveUi(43);
            SaveCheck(Plain(active.Editor.Html)=="协作窗口中新填写的进展","Reopening collaborative progress lost the latest revision");
            unchanged=fake.DailyAttempts;active.Save.PerformClick();await Task.Delay(60);
            SaveCheck(fake.DailyAttempts==unchanged,"Unchanged collaborative progress generated another revision");
            Console.WriteLine("PASS collaborative marker uses the actual append/merge path, survives reopening and skips unchanged revisions.");
        } catch(Exception error){testFailure=error;}
        if(active!=null)await CloseSaveUi(active);
        if(testFailure!=null)throw testFailure;
    }
    async Task TestOutstandingFromTaskWindow(ProgressSaveHttp fake) {
        const long id=44;
        var parent=await OpenSaveUi(id);
        Form child=null;Exception failure=null;
        autoSaveEnabled=true;
        autoSaveSeconds=1;
        Func<Form> findOutstanding=()=>Application.OpenForms.Cast<Form>().FirstOrDefault(form=>form.Text=="遗留事项 · 所有日期共享");
        try {
            SaveControls(parent.Dialog).OfType<Button>().Single(button=>button.Text=="遗留事项 · 所有日期共享").PerformClick();
            await SaveUntil(()=>(child=findOutstanding())!=null,"Task window did not open the outstanding editor");
            var controls=SaveControls(child).ToList();
            var input=controls.OfType<TextBox>().Single(box=>box.AccessibleName=="遗留事项内容");
            var note=controls.OfType<ProgressHtmlEditor>().Single();
            var priority=controls.OfType<ComboBox>().Single(box=>box.AccessibleName=="遗留事项优先级");
            var save=controls.OfType<Button>().Single(button=>button.Text=="添加一条");
            var feedback=child.Controls[0].Controls.OfType<Label>().Last();
            var list=controls.OfType<ListBox>().Single();
            SaveCheck(controls.OfType<Button>().Count(button=>button.Text=="窗口展示")==1,
                "Outstanding editor has duplicate window-display actions");
            var bulk=controls.OfType<Button>().Single(button=>button.AccessibleName=="批量导入遗留事项");
            child.PerformLayout();bulk.Parent.PerformLayout();
            SaveCheck(bulk.Text=="批量导入…" && bulk.Width>=80 && bulk.Height>=23 &&
                bulk.Parent.ClientRectangle.Contains(bulk.Bounds),"Bulk-import label or button is clipped");
            var editor=unsavedUpdateEditors.Last();
            var browser=(WebBrowser)note.Controls[0];
            await SaveUntil(()=>browser.Document!=null && browser.Document.GetElementById("progress-editor")!=null,"Outstanding note editor not ready");
            input.Text="从任务窗口新增";
            priority.SelectedIndex=3;
            var notePopup=await OpenPopout(child);
            var detachedNote=SaveControls(notePopup).OfType<ProgressHtmlEditor>().Single();
            var detachedContent=SaveControls(notePopup).OfType<TextBox>().Single();
            detachedContent.Text="从任务窗口新增并由小窗口修改";
            SaveCheck(input.Text==detachedContent.Text,"Detached item content did not synchronize to the original");
            input.Text="从任务窗口新增";
            SaveCheck(detachedContent.Text==input.Text,"Original item content did not synchronize to the popout");
            SaveCheck(detachedNote.SimulateUserHtmlForTest("<p>已经保存的备注</p>"),"Could not enter outstanding note in detached editor");
            SaveCheck(note.Html.Contains("已经保存的备注") && save.Enabled,"Detached outstanding note blocked saving or failed to synchronize");
            await SaveUntil(()=>HasDraftCache("outstanding",id,"new"),"Outstanding draft was not cached before saving");
            save.PerformClick();
            await SaveUntil(()=>save.Enabled,"Outstanding save button stayed disabled");
            SaveCheck(fake.OutstandingWrites==1,"Outstanding add wrote "+fake.OutstandingWrites+" records; feedback: "+feedback.Text);
            var savedItems=ReadShared(fake.Notes(id)).Items;
            SaveCheck(savedItems.Count==1,"Expected one persisted outstanding item, got "+savedItems.Count);
            var stored=savedItems[0];
            SaveCheck(OutstandingEditorText(stored.Html)=="从任务窗口新增" && Plain(stored.NoteHtml)=="已经保存的备注" && stored.Priority==3,
                "The single content write did not retain the text, note and selected priority");
            SaveCheck(fake.PriorityAttempts==0 && !editor.IsDirty() && !HasDraftCache("outstanding",id,"new") &&
                input.Text=="" && list.Items.Count==1 && feedback.Text.Contains("已正式保存"),
                "OUTSTANDING_SAVED_BUT_DIRTY: priority requests="+fake.PriorityAttempts+", draft="+HasDraftCache("outstanding",id,"new")+", input="+json.Serialize(input.Text)+", note="+json.Serialize(note.Html)+", feedback="+feedback.Text);
            child.Width=child.MinimumSize.Width;
            child.PerformLayout();
            save.Parent.PerformLayout();
            var visibleButtons=controls.OfType<Button>().Where(button=>button.Parent==save.Parent && button.Visible).ToArray();
            SaveCheck(visibleButtons.All(button=>save.Parent.ClientRectangle.Contains(button.Bounds)),
                "Bottom actions are clipped at minimum width");
            var taskButtons=visibleButtons.Select(button=>button==save?"save":button.Text).ToArray();
            SaveCheck(taskButtons.Contains("编辑所属任务"),"Task-entry outstanding window is missing the shared parent-edit action");

            // The detached note can still be loading a paste when Save is clicked.
            var delayedNote=new TaskCompletionSource<string>();
            var mirrorBrowser=(WebBrowser)detachedNote.Controls[0];
            ((ProgressHtmlEditorBridge)mirrorBrowser.ObjectForScripting).ReadClipboardHtmlAsync=()=>delayedNote.Task;
            mirrorBrowser.Document.InvokeScript("eval",new object[]{"pasteTaskTrace({preventDefault:function(){}})"});
            await SaveUntil(()=>note.IsPastePending,"Outstanding paste did not start");
            // MSHTML can populate a newly focused empty document while the other
            // window is still decoding the clipboard. This must not reset its queue.
            SaveCheck(note.SimulateUserHtmlForTest("<br>") && note.IsPastePending,
                "A focus placeholder in the main editor cancelled the detached paste");
            // A later genuine change must still remain a draft if the content request fails.
            input.Text="写入失败时保留";
            fake.FailNextOutstanding=true;
            save.PerformClick();
            bool waiting=!save.Enabled && fake.FailNextOutstanding;
            delayedNote.SetResult("<p>未完成粘贴的备注</p>");
            await SaveUntil(()=>!fake.FailNextOutstanding && save.Enabled,"Outstanding failure did not finish");
            SaveCheck(waiting && Plain(note.Html)=="未完成粘贴的备注","Save did not wait for the detached note paste. Waiting="+waiting+
                ", source="+json.Serialize(note.Html)+", mirror="+json.Serialize(detachedNote.Html)+", feedback="+feedback.Text);
            SaveCheck(fake.OutstandingWrites==1 && input.Text=="写入失败时保留" && editor.IsDirty() &&
                feedback.Text.Contains("fixture: outstanding content write failed"),"A failed content write discarded the draft");
            save.PerformClick();
            await SaveUntil(()=>fake.OutstandingWrites==2 && save.Enabled,"Outstanding retry did not finish");
            SaveCheck(ReadShared(fake.Notes(id)).Items.Any(item=>Plain(item.NoteHtml)=="未完成粘贴的备注"),
                "Retry lost the note pasted just before clicking save");
            // The browser can add this caret placeholder when the cleared editor regains focus.
            SaveCheck(note.SimulateUserHtmlForTest("<br>"),"Could not insert the browser's blank placeholder");
            await Task.Delay(1100);
            SaveCheck(ReadShared(fake.Notes(id)).Items.Count==2 && !editor.IsDirty() && !HasDraftCache("outstanding",id,"new") &&
                feedback.Text.Contains("已正式保存"),"Retry or subsequent autosave recreated a saved draft: draft="+HasDraftCache("outstanding",id,"new")+", input="+json.Serialize(input.Text)+", note="+json.Serialize(note.Html)+", feedback="+feedback.Text);
            SaveCheck(!unsavedUpdateEditors.First().IsDirty(),"Child save incorrectly marked the parent progress window dirty");

            child.Close();
            await SaveUntil(()=>child.IsDisposed,"Closing a saved outstanding window asked about a draft");
            SaveCheck(notePopup.IsDisposed,"Closing the outstanding original left its detached note window alive");
            await SaveUntil(()=>unsavedUpdateEditors.Count==1,"Outstanding window did not release its editor registration");
            WriteDraftCache("outstanding",id,"new",new OutstandingDraftCache{
                DraftId=stored.Id,Text=OutstandingEditorText(stored.Html),NoteHtml=stored.NoteHtml,Priority=stored.Priority
            });
            SaveControls(parent.Dialog).OfType<Button>().Single(button=>button.Text=="遗留事项 · 所有日期共享").PerformClick();
            await SaveUntil(()=>(child=findOutstanding())!=null,"Task window did not reopen outstanding editor");
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty() && !HasDraftCache("outstanding",id,"new"),
                "An older draft for an already saved item was restored as unsaved content");
            child.Close();
            await SaveUntil(()=>child.IsDisposed && unsavedUpdateEditors.Count==1,"Reopened clean editor did not close");

            ShowOutstandingItem(id,stored.Id);
            await SaveUntil(()=>(child=findOutstanding())!=null,"Outstanding row did not open the editor");
            var directSave=SaveControls(child).OfType<Button>().Single(button=>button.Text=="保存修改");
            var directButtons=SaveControls(child).OfType<Button>().Where(button=>button.Parent==directSave.Parent && button.Visible)
                .Select(button=>button==directSave?"save":button.Text).ToArray();
            SaveCheck(taskButtons.SequenceEqual(directButtons) && !unsavedUpdateEditors.Last().IsDirty(),
                "The task and outstanding-row entry points disagree on actions or reload saved content as dirty");
            child.Close();
            await SaveUntil(()=>child.IsDisposed,"Closing a reopened saved outstanding item asked about a draft");
            Console.WriteLine("PASS nested outstanding save, genuine failure and retry, clean close/reopen, and identical actions from both entry points.");
        } catch(Exception error){failure=error;}
        if(child!=null && !child.IsDisposed){unsavedUpdateEditors.Last().Discard();child.Close();}
        await CloseSaveUi(parent);
        if(failure!=null)throw failure;
    }
    async Task TestOutstandingUploadFailure(ProgressSaveHttp fake) {
        const long id=49;
        var lifetime=EditOutstanding(id,false,false);
        Form dialog=null;Exception failure=null;
        try {
            await SaveUntil(()=> {dialog=Application.OpenForms.Cast<Form>().FirstOrDefault(form=>form.Text=="遗留事项 · 所有日期共享");return dialog!=null;},
                "New outstanding editor did not open");
            var input=SaveControls(dialog).OfType<TextBox>().Single(box=>box.AccessibleName=="遗留事项内容");
            var editor=SaveControls(dialog).OfType<ProgressHtmlEditor>().Single();
            var save=SaveControls(dialog).OfType<Button>().Single(button=>button.Text=="添加一条");
            var feedback=dialog.Controls[0].Controls.OfType<Label>().Last();
            var browser=(WebBrowser)editor.Controls[0];
            await SaveUntil(()=>browser.Document!=null && browser.Document.GetElementById("progress-editor")!=null,"New outstanding note editor not ready");
            byte[] picture;
            using(var bitmap=new Bitmap(8,8))using(var stream=new MemoryStream()){bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);picture=stream.ToArray();}
            input.Text="上传失败也不能丢失的新遗留事项";
            byte[] replacement;
            using(var bitmap=new Bitmap(8,8))using(var stream=new MemoryStream()){
                bitmap.SetPixel(1,1,Color.Teal);bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);replacement=stream.ToArray();
            }
            var one=new PastedImage{Bytes=picture};var two=new PastedImage{Bytes=replacement};
            replaceDraftPictures(new List<PastedImage>{one});
            replaceDraftPictures(new List<PastedImage>{two});
            SaveCheck(ReadDraftCache<OutstandingDraftCache>("outstanding",id,"new").Pictures.Single().Bytes.SequenceEqual(replacement),
                "Replacing a picture without changing the count left stale bytes in the draft");
            replaceDraftPictures(new List<PastedImage>{one,two});
            replaceDraftPictures(new List<PastedImage>{two,one});
            var cached=ReadDraftCache<OutstandingDraftCache>("outstanding",id,"new").Pictures;
            SaveCheck(cached.Count==2 && cached[0].Bytes.SequenceEqual(replacement) && cached[1].Bytes.SequenceEqual(picture),
                "Changing picture order did not update the draft");
            int beforeUpload=fake.AttachmentWrites;
            fake.LoseImageReply=true;
            try{await UploadOutstandingPictures(id,new List<PastedImage>{one});}catch(HttpRequestException){}
            string interrupted=fake.LastImageName;
            SaveCheck(!fake.LoseImageReply && one.Id==0 && fake.AttachmentWrites==beforeUpload+1,"Lost upload reply was not simulated");
            await UploadOutstandingPictures(id,cached);
            SaveCheck(interrupted.StartsWith("tasktrace-progress-") && fake.LastImageName==interrupted && cached[1].Id>0,
                "The same pending picture changed its server upload identity after restoring a draft");
            replaceDraftPictures(new List<PastedImage>());
            replaceDraftPictures=null;
            Console.WriteLine("PASS outstanding draft cache retains same-count picture replacement and order.");
            editor.SimulateUserHtmlForTest("<p>新备注</p><img src=\"data:image/png;base64,"+Convert.ToBase64String(picture)+"\">");
            fake.FailNextAttachment=true;
            save.PerformClick();
            await SaveUntil(()=>!fake.FailNextAttachment && save.Enabled,"Failed upload did not finish");
            SaveCheck(feedback.Text.Contains(ProgressSaveHttp.AttachmentFailure) && input.Text.Contains("不能丢失") &&
                editor.ImageCount==1 && unsavedUpdateEditors.Last().IsDirty() && ReadShared(fake.Notes(id)).Items.Count==0,
                "Failed upload hid its actual cause or lost the draft: "+feedback.Text);
            save.PerformClick();
            await SaveUntil(()=>save.Enabled && ReadShared(fake.Notes(id)).Items.Count==1,"Upload retry did not save the retained draft: "+feedback.Text);
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty() && ReadShared(fake.Notes(id)).Items.Single().NoteHtml.Contains("<img"),
                "Upload retry left a dirty editor or lost the saved image");
            var legacyPictures=new List<PastedImage>{new PastedImage{Bytes=picture}};
            fake.FailNextAttachment=true;Exception uploadError=null;
            try{await UploadOutstandingPictures(id,legacyPictures);}catch(Exception error){uploadError=error;}
            SaveCheck(uploadError!=null && uploadError.Message.Contains(ProgressSaveHttp.AttachmentFailure) && legacyPictures[0].Id==0,
                "Legacy outstanding picture upload threw a null reference or lost the retry state");
            SaveCheck((await UploadOutstandingPictures(id,legacyPictures)).Contains("/attachments/") && legacyPictures[0].Id>0,
                "Legacy outstanding picture upload did not retry");
            var progressPictures=new List<PastedImage>{new PastedImage{Bytes=picture}};
            fake.FailNextAttachment=true;uploadError=null;
            try{await SaveProgress(50,DateTime.Today,"旧版进展图片入口","",progressPictures);}catch(Exception error){uploadError=error;}
            SaveCheck(uploadError!=null && uploadError.Message.Contains(ProgressSaveHttp.AttachmentFailure) && fake.Notes(50).Count==0 &&
                progressPictures[0].Id==0,"Legacy daily progress upload threw a null reference or saved an incomplete record");
            await SaveProgress(50,DateTime.Today,"旧版进展图片入口","",progressPictures);
            SaveCheck(fake.Notes(50).Count==1 && progressPictures[0].Id>0,"Legacy daily progress upload retry failed");
            Console.WriteLine("PASS new outstanding image upload failure shows its cause, retains input/images and retries; legacy body images share the same behavior.");
        } catch(Exception error){failure=error;}
        if(dialog!=null && !dialog.IsDisposed){unsavedUpdateEditors.Last().Discard();dialog.Close();}
        await SaveUntil(()=>lifetime.IsCompleted,"New outstanding note editor did not close");await lifetime;
        if(failure!=null)throw failure;
    }
    async Task TestOutstandingBodyConflict(ProgressSaveHttp fake,bool clearTitle) {
        long id=clearTitle?95:96;
        const string title="<p>保留正文</p>";
        string image="<p><img src=\"/api/v1/tasks/"+id+"/attachments/9901\"></p>";
        var row=new PendingItem{Id="shared",Html=title+image,NoteHtml="<p>备注</p>",Priority=3};
        fake.Seed(id,OutstandingListHtml(new[]{row}));
        var lifetime=EditOutstanding(id,false,false,row.Id);
        Form dialog=null;Exception failure=null;
        try {
            await SaveUntil(()=>{dialog=Application.OpenForms.Cast<Form>().FirstOrDefault(form=>form.Text=="遗留事项 · 所有日期共享");return dialog!=null;},"Shared editor did not open");
            var controls=SaveControls(dialog).ToList();
            var input=controls.OfType<TextBox>().Single(box=>box.AccessibleName=="遗留事项内容");
            var save=controls.OfType<Button>().Single(button=>button.Text=="保存修改");
            var feedback=dialog.Controls[0].Controls.OfType<Label>().Last();
            if(clearTitle)input.Clear();
            else controls.OfType<Button>().Single(button=>button.Text=="移除已有图片").PerformClick();
            row.Html=clearTitle?title:image;
            string latest=OutstandingListHtml(new[]{row});
            fake.Notes(id).Single()["comment"]=latest;
            save.PerformClick();
            await SaveUntil(()=>save.Enabled && feedback.Text!="正在保存遗留事项…","Competing removals did not finish");
            SaveCheck(Convert.ToString(fake.Notes(id).Single()["comment"])==latest && unsavedUpdateEditors.Last().IsDirty() &&
                feedback.Text.Contains("其他窗口"),"Independent removals emptied the shared item: "+feedback.Text);
            if(clearTitle)input.Text="合并后保留的新正文";
            else {
                using(var bitmap=new Bitmap(8,8))
                using(var stream=new MemoryStream()){
                    bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);
                    replaceDraftPictures(new List<PastedImage>{new PastedImage{Bytes=stream.ToArray()}});
                }
            }
            save.PerformClick();
            await SaveUntil(()=>save.Enabled && !unsavedUpdateEditors.Last().IsDirty(),"Corrected body did not save");
            var saved=ReadShared(fake.Notes(id)).Items.Single();
            SaveCheck((clearTitle?Plain(saved.Html)==input.Text:saved.Html.Contains("<img")) && !saved.Html.Contains("9901") &&
                Plain(saved.NoteHtml)=="备注","Correction lost content or restored an image");
            Console.WriteLine("PASS native competing removals block an empty item and accept a correction, clearTitle="+clearTitle);
        } catch(Exception error){failure=error;}
        if(dialog!=null && !dialog.IsDisposed){unsavedUpdateEditors.Last().Discard();dialog.Close();}
        await SaveUntil(()=>lifetime.IsCompleted,"Shared editor did not close");
        await lifetime;
        if(failure!=null)throw failure;
    }
    async Task TestWebOutstandingNotes(ProgressSaveHttp fake) {
        long taskId=48;
        string prefix="<h3 data-tasktrace-comment-type=\"outstanding\">TaskTrace 遗留事项清单</h3><ul><li data-id=\"web-note\" data-priority=\"2\"><p>网页遗留事项</p><aside data-tasktrace-outstanding-note=\"true\" hidden>";
        string suffix="</aside></li></ul>";
        using(var bitmap=new Bitmap(8,8))
        using(var stream=new MemoryStream()) {
            bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);
            fake.SeedAttachment(9901,stream.ToArray());
        }
        string legacy="<span data-tasktrace-outstanding-state='true' hidden data-done=true data-progress=45 data-reminder='2031-04-05T06:07:08Z'></span>";
        string legacyPrefix=prefix.Replace("<p>网页遗留事项</p>",legacy+"<p>第一行<br><br>第三行</p>");
        fake.Seed(taskId,legacyPrefix+"<p>网页添加的备注</p><ul><li><p>嵌套说明<br>下一行</p>"+
            "<img alt='A > B' data-tasktrace-src='/api/v1/tasks/48/attachments/9901' src='blob:preview'></li></ul>"+suffix);
        var lifetime=EditOutstanding(taskId,false,false,"web-note");
        Form dialog=null;Exception failure=null;
        try {
            await SaveUntil(()=> {dialog=Application.OpenForms.Cast<Form>().FirstOrDefault(form=>form.Text=="遗留事项 · 所有日期共享");return dialog!=null;},
                "Web-created outstanding note did not open its native editor");
            var editor=SaveControls(dialog).OfType<ProgressHtmlEditor>().Single();
            var browser=(WebBrowser)editor.Controls[0];
            await SaveUntil(()=>browser.Document!=null && browser.Document.GetElementById("progress-editor")!=null &&
                (browser.Document.GetElementById("progress-editor").InnerText??"").Contains("网页添加的备注"),
                "Saved web note was not visible in the actual native editor");
            SaveCheck((browser.Document.GetElementById("progress-editor").InnerText??"").Contains("嵌套说明") && editor.ImageCount==1,
                "Web note lost list text or its embedded attachment image");
            SaveCheck(SaveControls(dialog).OfType<ListBox>().Single().Items.Count==1,"Note bullets became extra outstanding items");
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty(),"Viewing a web-created note incorrectly marked the editor dirty");
            var save=SaveControls(dialog).OfType<Button>().Single(button=>button.Text=="保存修改");
            var feedback=dialog.Controls[0].Controls.OfType<Label>().Last();
            editor.SimulateUserHtmlForTest(editor.Html.Replace("网页添加的备注","悬浮窗修改网页备注"));
            save.PerformClick();
            await SaveUntil(()=>save.Enabled && feedback.Text!="正在保存遗留事项…","Saving the web note did not finish");
            var saved=ReadShared(fake.Notes(taskId)).Items.Single();
            SaveCheck(Plain(saved.NoteHtml).Contains("悬浮窗修改网页备注") && editor.ImageCount==1 &&
                ProgressEditorImageKeys(saved.NoteHtml).Single()=="/api/v1/tasks/48/attachments/9901" &&
                saved.NoteHtml.IndexOf("<li",StringComparison.OrdinalIgnoreCase)>=0 && Plain(saved.NoteHtml).Contains("下一行") &&
                saved.Done && saved.Completion==45 && saved.ReminderAt=="2031-04-05T06:07:08Z" &&
                saved.Html=="<p>第一行<br><br>第三行</p>" && !unsavedUpdateEditors.Last().IsDirty(),
                "Saving a web-created note lost legacy state, line breaks or nested image: "+feedback.Text);
            Console.WriteLine("PASS editing and saving a web-created outstanding note retains images and a clean saved baseline.");
            int uploads=fake.AttachmentWrites, writes=fake.OutstandingWrites;
            const string image="<img src='data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Wl6AAAAAElFTkSuQmCC'>";
            editor.SimulateUserHtmlForTest(editor.Html+"<p>失败后保留的共享备注</p>"+image);
            fake.OutstandingTransientFailures=2;
            save.PerformClick();
            await SaveUntil(()=>fake.OutstandingTransientFailures==0 && save.Enabled,"Shared note transient write failures did not finish");
            SaveCheck(unsavedUpdateEditors.Last().IsDirty() && feedback.Text.Contains("HTTP 500") && feedback.Text.Contains("/comments/") &&
                editor.ImageCount==2 && fake.AttachmentWrites==uploads+1 && fake.OutstandingWrites==writes,
                "Shared note failure lost its draft, duplicated images, or hid the failed stage: "+feedback.Text);
            fake.LoseNextOutstandingReply=true;
            save.PerformClick();
            await SaveUntil(()=>!fake.LoseNextOutstandingReply && save.Enabled,"Shared note retry did not finish");
            saved=ReadShared(fake.Notes(taskId)).Items.Single();
            SaveCheck(saved.NoteHtml.Contains("失败后保留的共享备注") && editor.ImageCount==2 && !unsavedUpdateEditors.Last().IsDirty() &&
                fake.AttachmentWrites==uploads+1 && fake.OutstandingWrites==writes+1,
                "Shared note retry re-uploaded its image, rewrote a committed note, or remained dirty: "+feedback.Text);
            Console.WriteLine("PASS shared note save with an actual editor image, transient 500, retained draft, lost successful response and no duplicate upload or comment write.");
            fake.Seed(taskId,prefix+"<p>网页刚更新的备注</p><p><img src=\"/api/v1/tasks/48/attachments/9901\"></p>"+suffix);
            ShowOutstandingItem(taskId,"web-note");
            await SaveUntil(()=>(browser.Document.GetElementById("progress-editor").InnerText??"").Contains("网页刚更新的备注"),
                "Reopening an existing outstanding window kept stale notes instead of reading the web update",1500);
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty(),"Refreshing web notes produced an unsaved-change prompt");
            fake.Notes(taskId).Last()["comment"]=prefix+suffix;
            ShowOutstandingItem(taskId,"web-note");
            await SaveUntil(()=>Plain(editor.Html)=="","Web note deletion was not refreshed");
            fake.Notes(taskId).Last()["comment"]=prefix+"<p>网页后来补充的备注</p>"+suffix;
            ShowOutstandingItem(taskId,"web-note");
            await SaveUntil(()=>Plain(editor.Html)=="网页后来补充的备注","A web note added after opening an empty native note stayed blank");
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty(),"Web empty-to-filled note refresh created a false unsaved prompt");
            editor.SimulateUserHtmlForTest("<p>悬浮窗单独修改备注文字</p>");
            fake.Notes(taskId).Last()["comment"]=prefix+"<p>网页后来补充的备注</p><p><img src=\"/api/v1/tasks/48/attachments/9901\"></p>"+suffix;
            save.PerformClick();
            await SaveUntil(()=>save.Enabled && feedback.Text!="正在保存遗留事项…","Concurrently appended note image save did not finish");
            saved=ReadShared(fake.Notes(taskId)).Items.Single();
            SaveCheck(saved.NoteHtml.Contains("悬浮窗单独修改备注文字") && editor.ImageCount==1 && !unsavedUpdateEditors.Last().IsDirty(),
                "Remote picture and local note text did not survive the first Save click: "+feedback.Text);
            Console.WriteLine("PASS native Save combines a pending text correction with a concurrent image-only web paragraph.");
            const string p1="<p>甲</p>",p2="<p>乙</p>",p3="<p>丙</p>",p4="<p>新增</p>";
            fake.Notes(taskId).Last()["comment"]=prefix+p1+p2+p3+suffix;
            ShowOutstandingItem(taskId,"web-note");
            await SaveUntil(()=>Plain(editor.Html).Contains("丙") && editor.ImageCount==0,"Concurrent note baseline not displayed");
            editor.SimulateUserHtmlForTest(p1+p2+"<p>本机改丙</p>");
            fake.Notes(taskId).Last()["comment"]=prefix+p1+p2+p3+p4+suffix;
            int originalWrites=fake.OutstandingWrites;
            fake.LoseNextOutstandingReply=true;fake.FailRecheckAfterLostReply=true;
            save.PerformClick();
            await SaveUntil(()=>save.Enabled && !fake.LoseNextOutstandingReply && !fake.FailRecheckAfterLostReply,"Lost reply and failed recheck did not return to editor");
            SaveCheck(unsavedUpdateEditors.Last().IsDirty() && fake.OutstandingWrites==originalWrites+1 && Plain(editor.Html).Contains("本机改丙"),
                "Interrupted merge lost its local input: "+feedback.Text);
            save.PerformClick();
            await SaveUntil(()=>save.Enabled && feedback.Text!="正在保存遗留事项…","Retry after committed merge did not finish");
            saved=ReadShared(fake.Notes(taskId)).Items.Single();
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty() && fake.OutstandingWrites==originalWrites+1 &&
                SameProgressEditorContent(saved.NoteHtml,p1+p2+"<p>本机改丙</p>"+p4),"Manual retry duplicated, rejected or overwrote the merged append: "+feedback.Text);
            editor.SimulateUserHtmlForTest(p1+"<p>本机改乙</p><p>本机改丙</p>"+p4);
            fake.Notes(taskId).Last()["comment"]=prefix+p2+"<p>本机改丙</p>"+p4+suffix;
            fake.LoseNextOutstandingReply=true;
            save.PerformClick();
            await SaveUntil(()=>save.Enabled && feedback.Text!="正在保存遗留事项…","Retry after independent deletion did not finish");
            saved=ReadShared(fake.Notes(taskId)).Items.Single();
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty() && fake.OutstandingWrites==originalWrites+2 &&
                SameProgressEditorContent(saved.NoteHtml,"<p>本机改乙</p><p>本机改丙</p>"+p4),"Automatic retry revived a deleted paragraph or lost an edit: "+feedback.Text);
            Console.WriteLine("PASS open native note: independent append/deletion, lost response, automatic and manual retries preserve one merged save.");
            int beforeRefresh=fake.HistoryReads;
            var held=new TaskCompletionSource<bool>();fake.HeldHistory=held;
            ShowOutstandingItem(taskId,"web-note");
            ShowOutstandingItem(taskId,"web-note");
            SaveCheck(fake.HistoryReads==beforeRefresh+1,"Repeated reopening started duplicate in-flight refreshes");
            editor.SimulateUserHtmlForTest("<p>读取网页期间输入的本地备注</p>");
            held.SetResult(true);
            await Task.Delay(150);
            SaveCheck(Plain(editor.Html)=="读取网页期间输入的本地备注","An in-flight refresh overwrote newly typed notes");
            editor.SimulateUserHtmlForTest("<p>悬浮窗尚未保存的备注</p>");
            fake.Seed(taskId,prefix+"<p>网页的另一条修改</p>"+suffix);
            ShowOutstandingItem(taskId,"web-note");
            await Task.Delay(150);
            SaveCheck((browser.Document.GetElementById("progress-editor").InnerText??"").Contains("悬浮窗尚未保存的备注"),
                "External refresh overwrote an unsaved note");
            Console.WriteLine("PASS web-created notes, nested lists and inline images load; reopening refreshes clean windows and protects local drafts.");
        } catch(Exception error){failure=error;}
        if(dialog!=null && !dialog.IsDisposed){unsavedUpdateEditors.Last().Discard();dialog.Close();}
        await SaveUntil(()=>lifetime.IsCompleted,"Web note editor did not close");
        await lifetime;
        if(failure!=null)throw failure;
    }
    async Task TestBoundedSaveRecovery(ProgressSaveHttp fake) {
        SaveUi ui=null;Exception failure=null;var originalTimeout=floatingSaveTimeout;
        try {
            ui=await OpenSaveUi(52);floatingSaveTimeout=TimeSpan.FromMilliseconds(180);
            SilentProgressEdit(ui,"服务无响应也保留这段输入");fake.HangNextWrite=true;
            int cancelled=fake.CancelledWrites;
            ui.Save.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled && fake.CancelledWrites==cancelled+1,"Unresponsive save did not stop at its deadline",2000);
            SaveCheck(Plain(ui.Editor.Html)=="服务无响应也保留这段输入" && unsavedUpdateEditors.Last().IsDirty() &&
                ui.Feedback.Text.Contains("超时"),"Save timeout lost input or left controls disabled: "+ui.Feedback.Text);
            floatingSaveTimeout=originalTimeout;
            await PressSave(ui,fake,fake.DailyWrites+1,"Retry after a cancelled save failed");
            SaveCheck(SavedDay(fake,52,DateTime.Today)=="服务无响应也保留这段输入","Retry lost progress");
            await CloseSaveUi(ui);ui=null;

            ui=await OpenSaveUi(53);SilentProgressEdit(ui,"写入成功但刷新失败");fake.FailHistoryAfterNextDailyWrite=true;
            int expectedWrites=fake.DailyWrites+1;ui.Save.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled && fake.DailyWrites==expectedWrites,"Post-save read failure left Save disabled");
            SaveCheck(ui.Feedback.Text.Contains("已保存") && ui.Feedback.Text.Contains("刷新未完成") &&
                !unsavedUpdateEditors.Last().IsDirty(),"A committed save was falsely reported as failed: "+ui.Feedback.Text);
            int writes=fake.DailyWrites;ui.Save.PerformClick();await Task.Delay(80);
            SaveCheck(fake.DailyWrites==writes,"A post-save refresh failure caused a duplicate save");
            await CloseSaveUi(ui);ui=null;

            ui=await OpenSaveUi(54);SilentProgressEdit(ui,"保存完成后读取超时也不能重复提交");
            floatingSaveTimeout=TimeSpan.FromMilliseconds(180);fake.CancelHistoryAfterNextDailyWrite=true;
            expectedWrites=fake.DailyWrites+1;ui.Save.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled && fake.DailyWrites==expectedWrites,"Post-commit timeout did not restore Save");
            SaveCheck(ui.Feedback.Text.Contains("已保存") && ui.Feedback.Text.Contains("不需要再次保存") && !unsavedUpdateEditors.Last().IsDirty(),
                "A post-commit timeout incorrectly encouraged resubmitting a saved record");
            floatingSaveTimeout=originalTimeout;await CloseSaveUi(ui);ui=null;

            foreach(bool collaborative in new[]{false,true}) {
                long id=collaborative?56:55;
                if(collaborative)fake.Seed(id,"<h3>每日进展 · "+DateTime.Today.ToString("yyyy-MM-dd")+"</h3><p>旧记录</p>"+FloatingTeamMarkerHtml("old-retry-record",Environment.UserName));
                ui=await OpenSaveUi(id);SilentProgressEdit(ui,"响应丢失后的安全重试");
                int posts=fake.DailyPosts,attempts=fake.DailyAttempts;
                fake.LoseNextDailyReply=true;ui.Save.PerformClick();
                await SaveUntil(()=>fake.DailyAttempts==attempts+2 && ui.Save.Enabled,"One click did not recover a lost write response");
                SaveCheck(fake.DailyPosts==posts+1 && DailyHistory(fake.Notes(id)).Count(note=>DayOf(note)==DateTime.Today.ToString("yyyy-MM-dd"))==1 &&
                    !unsavedUpdateEditors.Last().IsDirty(),"Lost-response retry duplicated a daily record or retained dirty state");
                await CloseSaveUi(ui);ui=null;
            }
            var gate=RetainOutstandingWriteLock(57);await gate.Semaphore.WaitAsync();
            floatingSaveTimeout=TimeSpan.FromMilliseconds(100);bool stopped=false;
            try {using(BeginFloatingSave())await WriteShared(57,new SharedList());}catch(OperationCanceledException){stopped=true;}
            SaveCheck(stopped && gate.Users==1 && gate.Semaphore.CurrentCount==0,"Cancelling a waiting list write released another editor's lock");
            ReleaseOutstandingWriteLock(57,gate);
            SaveCheck(!outstandingWriteGates.ContainsKey(57),"Timed-out list wait leaked its per-task gate");
            floatingSaveTimeout=originalTimeout;
            using(BeginFloatingSave())await WriteShared(57,new SharedList());
            SaveCheck(!SaveCancellation.IsCancellationRequested,"A save deadline leaked into the next operation");
            Console.WriteLine("PASS bounded no-response save, input/retry recovery, successful-save read failures, ordinary/shared lost-response deduplication and lock cleanup.");
        } catch(Exception error){failure=error;}
        floatingSaveTimeout=originalTimeout;
        if(ui!=null)await CloseSaveUi(ui);
        if(failure!=null)throw failure;
    }
    async Task TestFirstProgressAttempt(ProgressSaveHttp fake) {
        SaveUi ui=null;Exception failure=null;
        try {
            const long taskId=58;
            ui=await OpenSaveUi(taskId);
            string picture;
            using(var bitmap=new Bitmap(37,25))
            using(var stream=new MemoryStream()) {
                bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);
                picture="data:image/png;base64,"+Convert.ToBase64String(stream.ToArray());
            }
            var clipboard=new TaskCompletionSource<string>();
            ((ProgressHtmlEditorBridge)((WebBrowser)ui.Editor.Controls[0]).ObjectForScripting).ReadClipboardHtmlAsync=()=>clipboard.Task;
            var popup=await OpenPopout(ui.Dialog);
            var mirror=SaveControls(popup).OfType<ProgressHtmlEditor>().Single();
            var browser=(WebBrowser)mirror.Controls[0];
            browser.Document.InvokeScript("eval",new object[]{"var e=document.getElementById('progress-editor'),r=document.createRange(),s=window.getSelection();r.selectNodeContents(e);r.collapse(false);s.removeAllRanges();s.addRange(r);rememberTaskTraceRange()"});
            browser.Document.InvokeScript("eval",new object[]{"pasteTaskTrace({preventDefault:function(){}})"});
            await SaveUntil(()=>ui.Editor.IsPastePending,"Paste had not started");
            int writes=fake.DailyWrites,attempts=fake.DailyAttempts,attachments=fake.AttachmentWrites,renewals=fake.Renewals,reads=fake.HistoryReads;
            fake.BusyNextProgress=true;fake.BusyNextImage=true;fake.ExpireNextImage=true;
            ui.Save.PerformClick();
            SaveCheck(!ui.Save.Enabled && ui.Feedback.Text.Contains("正在读取粘贴") && writes==fake.DailyWrites,"Save did not wait for pending paste");
            clipboard.SetResult("<p>一次点击保存<img src='"+picture+"'>当天进展</p>");
            try {await SaveUntil(()=>ui.Save.Enabled && fake.DailyWrites==writes+1,"One click did not finish paste and recover temporary save failures");}
            catch(Exception error){throw new Exception(error.Message+" Feedback="+ui.Feedback.Text+" Editor="+Plain(ui.Editor.Html)+" PastePending="+ui.Editor.IsPastePending+" Save="+ui.Save.Enabled+" Attachments="+(fake.AttachmentWrites-attachments)+" Renewals="+(fake.Renewals-renewals)+" Daily attempts="+(fake.DailyAttempts-attempts),error);}
            SaveCheck(fake.DailyAttempts==attempts+2 && fake.AttachmentWrites==attachments+1 && fake.Renewals==renewals+1 &&
                fake.HistoryReads==reads+1 && fake.Notes(taskId).Count==1 && ReadShared(fake.Notes(taskId)).CommentId==0 &&
                SavedDay(fake,taskId,DateTime.Today).Contains("一次点击保存") && !unsavedUpdateEditors.Last().IsDirty(),
                "One-click save repeated an attachment, initialized an empty list or lost the pending paste");
            await CloseSaveUi(ui);ui=null;
            ui=await OpenSaveUi(taskId);
            int puts=fake.DailyPuts;
            SilentProgressEdit(ui,"重新打开后编辑本地进展");
            await PressSave(ui,fake,fake.DailyWrites+1,"Reopened local progress did not save");
            SaveCheck(fake.DailyPuts==puts+1 && fake.Notes(taskId).Count==1,"Local progress marker switched ordinary updates to append mode");
            await CloseSaveUi(ui);ui=null;
            ui=await OpenSaveUi(59);
            string secondPicture;
            using(var bitmap=new Bitmap(38,25))
            using(var stream=new MemoryStream()) {
                bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);
                secondPicture="data:image/png;base64,"+Convert.ToBase64String(stream.ToArray());
            }
            ui.Editor.SimulateUserHtmlForTest("<p>两张图片<img src='"+picture+"'><img src='"+secondPicture+"'></p>");
            writes=fake.DailyWrites;attachments=fake.AttachmentWrites;
            int failedAttempt=fake.AttachmentAttempts+2;fake.FailAttachmentAttempt=failedAttempt;
            ui.Save.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled && fake.AttachmentAttempts==failedAttempt,"Second attachment failure did not settle");
            SaveCheck(fake.AttachmentWrites==attachments+1 && fake.DailyWrites==writes && unsavedUpdateEditors.Last().IsDirty(),
                "Save lost the draft, discarded the first uploaded image or committed an incomplete progress entry");
            await PressSave(ui,fake,writes+1,"Progress did not retry after partial image upload");
            SaveCheck(fake.AttachmentWrites==attachments+2 && ui.Editor.ImageCount==2,"Retry duplicated an already uploaded progress image");
            var undoReady=new TaskCompletionSource<bool>();
            Func<string,Task<string>> simultaneousUndo=async group=>{
                using(BeginUndoGroup(group)){await undoReady.Task;return undoGroup.Value;}
            };
            var first=simultaneousUndo("first-progress-save");
            var second=simultaneousUndo("second-progress-save");
            undoReady.SetResult(true);
            SaveCheck(await first=="first-progress-save" && await second=="second-progress-save" && undoGroup.Value==null,
                "Saving on two modeless editors mixed undo groups");
            Console.WriteLine("PASS first click waits for paste, renews attachment authorization, retries busy writes, and persists one local progress record without an empty checklist.");
        } catch(Exception error){failure=error;}
        if(ui!=null)await CloseSaveUi(ui);
        if(failure!=null)throw failure;
    }
    async Task TestEditorContentSafety(ProgressSaveHttp fake) {
        var failures=new List<string>();
        const long taskId=60;
        string heading="<h3>每日进展 · "+DateTime.Today.ToString("yyyy-MM-dd")+"</h3>";
        string path="/api/v1/tasks/60/attachments/9801";
        string tag="<img src=\""+path+"\">";
        string original="<p>前文"+tag+"后文</p>";
        string moved="<p>前文后文"+tag+"</p>";
        using(var bitmap=new Bitmap(20,15))
        using(var stream=new MemoryStream()) {
            bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);
            fake.SeedAttachment(9801,stream.ToArray());
        }
        int uploads=fake.AttachmentWrites;
        if(SameProgressEditorContent(original,moved) || SameOutstandingNoteEditorContent(original,moved))
            failures.Add("Moving an image relative to text was treated as an unchanged document");
        fake.Seed(taskId,heading+original);
        fake.FailNextDownload=true;
        var ui=await OpenSaveUi(taskId);
        try {
            ui.Editor.SimulateUserHtmlForTest(ui.Editor.Html.Replace("前文","修改前文"));
            await PressSave(ui,fake,fake.DailyWrites+1,"Editing next to an unavailable image failed");
            string saved=Convert.ToString(fake.Notes(taskId).Single()["comment"]);
            if(!saved.Contains("修改前文") || !saved.Contains(path) || saved.Contains("加载失败") || ui.Editor.ImageCount!=1)
                failures.Add("Editing progress after an image read failure erased the attachment or persisted the error text");
            foreach(bool note in new[]{true,false}) {
                fake.FailNextDownload=true;
                var prepared=note?await PrepareOutstandingNoteEditorHtml(taskId,original):await PrepareTaskDescriptionEditorHtml(taskId,original);
                string html=prepared.Replace("后文","修改后文");
                var result=note?await PersistOutstandingNoteEditorImages(taskId,html,new Dictionary<string,long>()):await PersistTaskDescriptionEditorImages(taskId,html);
                if(!result.Contains("修改后文") || !result.Contains(path) || result.Contains("加载失败"))
                    failures.Add((note?"Outstanding note":"Description")+" lost its image reference after a preview failure");
            }
            if(fake.AttachmentWrites!=uploads)failures.Add("Restoring an unavailable preview uploaded a new attachment");
            int taskReads=fake.TaskReads,renewals=fake.Renewals,attempts=fake.DownloadAttempts;
            fake.ExpireDownload=fake.BusyDownload=true;
            string ready=await PrepareProgressEditorHtml(taskId,original);
            SaveCheck(ready.Contains("data:image/png") && fake.Renewals==renewals+1 && fake.TaskReads==taskReads && fake.DownloadAttempts==attempts+3,
                "A preview could not recover from a session refresh and a busy response without extra task reads");
            string inline=System.Text.RegularExpressions.Regex.Match(ui.Editor.Html,@"<img\b[^>]*>",System.Text.RegularExpressions.RegexOptions.IgnoreCase).Value;
            ui.Editor.SimulateUserHtmlForTest("<p>修改前文后文"+inline+"</p>");
            await PressSave(ui,fake,fake.DailyWrites+1,"Moving the existing image did not trigger a write");
            SaveCheck(Convert.ToString(fake.Notes(taskId).Single()["comment"]).Contains("后文<img") && fake.AttachmentWrites==uploads,
                "Moving an existing image lost its position or duplicated its attachment");
        } catch(Exception error) {failures.Add(error.Message);}
        await CloseSaveUi(ui);

        ui=await OpenSaveUi(61);
        var yesterday=DateTime.Today.AddDays(-1);
        try {
            var clipboard=new TaskCompletionSource<string>();
            var browser=(WebBrowser)ui.Editor.Controls[0];
            ((ProgressHtmlEditorBridge)browser.ObjectForScripting).ReadClipboardHtmlAsync=()=>clipboard.Task;
            browser.Document.InvokeScript("eval",new object[]{"pasteTaskTrace({preventDefault:function(){}})"});
            await SaveUntil(()=>ui.Editor.IsPastePending,"Pending-paste date fixture did not start");
            int reads=fake.HistoryReads;
            ui.Day.Value=yesterday;
            clipboard.SetResult("<p>切换前粘贴</p>");
            await SaveUntil(()=>fake.HistoryReads>reads && !ui.Editor.IsPastePending && ui.Day.Value==yesterday && !ui.Editor.IsReadOnly,"Date change after paste did not finish");
            if(Plain(ui.Editor.Html)!="")failures.Add("A pending paste leaked to a different day");
            ui.Day.Value=DateTime.Today;
            await SaveUntil(()=>!ui.Editor.IsReadOnly && Plain(ui.Editor.Html)=="切换前粘贴","Original date did not restore its pasted draft");
            if(Plain(ui.Editor.Html)!="切换前粘贴")failures.Add("Switching dates dropped an in-flight paste");
        } catch(Exception error) {failures.Add(error.Message);}
        await CloseSaveUi(ui);

        fake.Seed(62,"<h3>每日进展 · "+yesterday.ToString("yyyy-MM-dd")+"</h3><p>昨日原文</p>");
        ui=await OpenSaveUi(62);
        try {
            ui.Day.Value=yesterday;
            await SaveUntil(()=>Plain(ui.Editor.Html)=="昨日原文" && !ui.Editor.IsReadOnly,"Yesterday could not load");
            SilentProgressEdit(ui,"昨天草稿");
            ui.Day.Value=DateTime.Today;
            await SaveUntil(()=>Plain(ui.Editor.Html)=="" && !ui.Editor.IsReadOnly,"Today could not load");
            SilentProgressEdit(ui,"今天草稿");
            int writes=fake.DailyWrites;
            fake.FailNextHistory=true;
            try {
                if(await unsavedUpdateEditors.Last().Save())failures.Add("Multi-date save reported success despite a failed date read");
            } catch(Exception) {failures.Add("A failed date read escaped the save-all/close callback");}
            if(ui.Day.Value!=DateTime.Today || Plain(ui.Editor.Html)!="今天草稿" || fake.DailyWrites!=writes)
                failures.Add("Failed multi-date save left another date selected with the previous draft");
            {
                SaveCheck(await unsavedUpdateEditors.Last().Save(),"Retry of multi-date save failed");
                SaveCheck(SavedDay(fake,62,DateTime.Today)=="今天草稿" && SavedDay(fake,62,yesterday)=="昨天草稿",
                    "Multi-date save crossed drafts after retry");
            }
        } catch(Exception error) {failures.Add(error.Message);}
        await CloseSaveUi(ui);
        var held=new TaskCompletionSource<bool>();
        fake.Seed(66,"<h3>每日进展 · "+yesterday.ToString("yyyy-MM-dd")+"</h3><p>慢图片<img src=\"/api/v1/tasks/66/attachments/9801\"></p>");
        ui=await OpenSaveUi(66);
        try {
            var popup=await OpenPopout(ui.Dialog);
            var mirror=SaveControls(popup).OfType<ProgressHtmlEditor>().Single();
            SilentProgressEdit(ui,"等待期间保留的今天草稿");
            fake.HeldDownload=held;ui.Day.Value=yesterday;
            await SaveUntil(()=>fake.HeldDownload==null,"The delayed image fixture did not start");
            bool guarded=ui.Editor.IsReadOnly && mirror.IsReadOnly;
            ui.Day.Value=DateTime.Today;
            held.SetResult(true);
            await SaveUntil(()=>!ui.Editor.IsReadOnly && !mirror.IsReadOnly,"A stale read left editors locked");
            if(!guarded || Plain(ui.Editor.Html)!="等待期间保留的今天草稿" || Plain(mirror.Html)!=Plain(ui.Editor.Html))
                failures.Add("A delayed image replaced another date or allowed input during the switch");
        } catch(Exception error) {failures.Add(error.Message);held.TrySetResult(true);}
        await CloseSaveUi(ui);
        string untouched=DateTime.Today.AddDays(-5).ToString("yyyy-MM-dd");
        WriteDraftCache("progress",63,untouched,new ProgressDraft{Html="<p>其他日期的草稿</p>"});
        WriteDraftCache("progress",63,untouched,new ProgressDraft{Html="<p>先前恢复的草稿</p>"});
        ui=await OpenSaveUi(63);
        SilentProgressEdit(ui,"仅放弃今天的内容");
        await CloseSaveUi(ui);
        var recovered=ReadDraftCache<ProgressDraft>("progress",63,untouched);
        if(recovered==null || !recovered.Html.Contains("先前恢复"))failures.Add("Discarding today removed an unrelated recovery draft");
        SaveCheck(failures.Count==0,String.Join("\r\n",failures));
        Console.WriteLine("PASS image positioning, missing-preview retention, pending paste and failed multi-date close/save recovery.");
    }
    enum LostReplyCase {
        Replaced=84,Corrected,ArchivedPut,HiddenNextStep,NewerRow,ContinueLocal,SharedOrigin,FailedRead,ContinueShared,Sibling
    }
    async Task TestProgressRetryReceipts(ProgressSaveHttp fake) {
        string day=DateTime.Today.ToString("yyyy-MM-dd");
        string heading="<h3>每日进展 · "+day+"</h3>";
        var failures=new List<string>();
        foreach(LostReplyCase scenario in Enum.GetValues(typeof(LostReplyCase))) {
            int id=(int)scenario;
            bool editAgain=scenario==LostReplyCase.HiddenNextStep || scenario==LostReplyCase.NewerRow ||
                scenario==LostReplyCase.ContinueLocal || scenario==LostReplyCase.ContinueShared;
            if(scenario==LostReplyCase.Sibling)fake.Seed(id,heading+"<p>共同起点</p>"+FloatingTeamMarkerHtml("origin",Environment.UserName));
            if(scenario==LostReplyCase.ArchivedPut)fake.Seed(id,heading+"<p>待更新</p>");
            WriteDraftCache("progress",id,day,new ProgressDraft{Html="<p>原草稿</p>"});
            var ui=await OpenSaveUi(id);
            try {
                var history=SaveControls(ui.Dialog).OfType<Button>().Single(button=>button.Text=="查看历史进展");
                var notes=fake.Notes(id);
                int writes=fake.DailyWrites,attempts=fake.DailyAttempts,reads=fake.HistoryReads;
                fake.AfterLostDailyReply=delegate(Dictionary<string,object> row) {
                    string html=(string)row["comment"];
                    if(scenario==LostReplyCase.Replaced) {
                        string parent=ReadFloatingTeamMarker(html).id;
                        fake.Seed(id,"<h3 data-tasktrace-team-merged=\""+parent+"\">每日进展 · "+day+"</h3><p>协作修改</p>"+FloatingTeamMarkerHtml("peer-edit",Environment.UserName));
                    }
                    if(scenario==LostReplyCase.Corrected)row["comment"]=html.Replace("原草稿","网页修改");
                    if(scenario==LostReplyCase.ArchivedPut)row["progress_archived"]=true;
                    if(editAgain)fake.FailNextProgress=true;
                    if(scenario==LostReplyCase.SharedOrigin || scenario==LostReplyCase.ContinueShared)row["comment"]=html.Replace("<h3>","<h3 data-tasktrace-team-merged=\""+EmptyProgressDay+"\">");
                    if(scenario==LostReplyCase.FailedRead)fake.FailNextHistory=true;
                    if(scenario==LostReplyCase.Sibling) {
                        fake.Seed(id,"<h3 data-tasktrace-team-merged=\"origin\">每日进展 · "+day+"</h3><p>离线进展</p>"+FloatingTeamMarkerHtml("offline",Environment.UserName));
                        notes.Last()["created"]=notes.First()["created"];
                        SaveCheck(DailyHistory(notes).Single() is ConcurrentProgress,"Fixture did not create a concurrent branch");
                    }
                };
                fake.LoseNextDailyReply=true;
                ui.Save.PerformClick();
                await SaveUntil(()=>ui.Save.Enabled,"Lost progress reply did not finish");
                SaveCheck(fake.DailyWrites==writes+1 && fake.DailyAttempts==attempts+(scenario==LostReplyCase.ArchivedPut?1:2),"Unexpected initial attempts after lost reply");
                if(scenario==LostReplyCase.SharedOrigin) {
                    SaveCheck(!unsavedUpdateEditors.Last().IsDirty() && ui.Feedback.Text.Contains("正式保存") &&
                        fake.HistoryReads==reads+1,"A legitimate shared first-write receipt was rejected or read twice: "+ui.Feedback.Text);
                    continue;
                }
                if(scenario==LostReplyCase.FailedRead) {
                    if(!unsavedUpdateEditors.Last().IsDirty() || !HasDraftCache("progress",id,day))
                        failures.Add("Failed verification of replay cleared the cached draft");
                    ui.Save.PerformClick();
                    await SaveUntil(()=>ui.Save.Enabled,"Second verification did not return");
                    SaveCheck(fake.DailyWrites==writes+1 && notes.Count==1 && !unsavedUpdateEditors.Last().IsDirty(),
                        "Verifying a retained draft duplicated the write or left it dirty");
                    continue;
                }
                string draft="原草稿";
                if(editAgain) {
                    // The first POST reached storage. The immediate repeat was unavailable
                    // and the user continued editing before clicking Save again.
                    if(scenario==LostReplyCase.HiddenNextStep)notes.Single()["comment"]=((string)notes.Single()["comment"]).Replace("</h3>",
                        "</h3><p><strong>遗留问题 / 下一步</strong></p><p>网页补充</p>");
                    if(scenario==LostReplyCase.NewerRow)fake.Seed(id,heading+"<p>网页新版本</p>"+FloatingTeamMarkerHtml("local-progress-newer",Environment.UserName));
                    draft="继续修改";
                    SilentProgressEdit(ui,draft);
                    ui.Save.PerformClick();
                    await SaveUntil(()=>ui.Save.Enabled,"Edited draft retry did not finish");
                    if(scenario==LostReplyCase.ContinueShared) {
                        SaveCheck(fake.DailyWrites==writes+2 && notes.Count==2 && SavedDay(fake,id,DateTime.Today)==draft &&
                            !unsavedUpdateEditors.Last().IsDirty() && TeamMergedIds((string)notes.Last()["comment"]).Contains(
                                ReadFloatingTeamMarker((string)notes.First()["comment"]).id),
                            "Further edits did not advance from the exact shared first receipt: "+ui.Feedback.Text);
                        continue;
                    }
                    if(scenario==LostReplyCase.ContinueLocal) {
                        SaveCheck(fake.DailyWrites==writes+2 && notes.Count==1 && SavedDay(fake,id,DateTime.Today)==draft &&
                            !unsavedUpdateEditors.Last().IsDirty(),"Could not continue editing an exact, active first write");
                        continue;
                    }
                }
                if(history.Text!="核对最新进展" || fake.DailyWrites!=writes+1 || Plain(ui.Editor.Html)!=draft ||
                    !unsavedUpdateEditors.Last().IsDirty() || !HasDraftCache("progress",id,day))
                    failures.Add(scenario+" accepted stale receipt or rewrote a peer change: "+ui.Feedback.Text);
                else {
                    attempts=fake.DailyAttempts;
                    SaveCheck(!await unsavedUpdateEditors.Last().Save() && fake.DailyAttempts==attempts,
                        "Save-and-close bypassed a stale progress receipt");
                }
            } finally {
                if(!ui.Dialog.IsDisposed){unsavedUpdateEditors.Last().Discard();ui.Dialog.Close();}
            }
        }
        SaveCheck(failures.Count==0,String.Join("\r\n",failures));
        Console.WriteLine("PASS lost progress replies require a current, matching receipt and keep drafts across stale, archived and unverified retries.");
    }
    async Task TestProtectedProgressUpdate(ProgressSaveHttp fake) {
        var today=DateTime.Today;
        string heading="<h3>每日进展 · "+today.ToString("yyyy-MM-dd")+"</h3>";
        fake.Seed(65,heading+"<p>原进展</p>");
        var ui=await OpenSaveUi(65);
        Exception failure=null;
        try {
            SilentProgressEdit(ui,"悬浮窗的草稿");
            ui.Day.Value=today.AddDays(-1);
            await SaveUntil(()=>Plain(ui.Editor.Html)=="" && !ui.Editor.IsReadOnly,"Could not switch away from today's draft");
            fake.Notes(65).Single()["comment"]=heading+"<p>网页刚刚修改</p>";
            ui.Day.Value=today;
            await SaveUntil(()=>Plain(ui.Editor.Html)=="悬浮窗的草稿" && !ui.Editor.IsReadOnly,"Returning to today lost the draft");
            int writes=fake.DailyWrites;
            ui.Save.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled,"The conflicting save did not return");
            SaveCheck(ui.Feedback.Text.Contains("其他版本") && fake.DailyWrites==writes && SavedDay(fake,65,today)=="网页刚刚修改" &&
                Plain(ui.Editor.Html)=="悬浮窗的草稿" && unsavedUpdateEditors.Last().IsDirty(),
                "A restored progress draft overwrote the web edit or lost the local text: "+ui.Feedback.Text);
            var review=SaveControls(ui.Dialog).OfType<Button>().Single(button=>button.Text=="核对最新进展");
            review.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled && review.Text=="查看历史进展","Review did not return to the editor");
            SaveCheck(fake.DailyWrites==writes && Plain(ui.Editor.Html)=="悬浮窗的草稿","Review saved or discarded local text");
            fake.Notes(65).Single()["comment"]=heading+"<p>核对后网页又有更新</p>";
            ui.Save.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled && review.Text=="核对最新进展","A new edit after review must require fresh confirmation");
            SaveCheck(fake.DailyWrites==writes && SavedDay(fake,65,today)=="核对后网页又有更新","Review bypassed a newer change");
            review.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled && review.Text=="查看历史进展","Could not confirm the latest progress");
            SilentProgressEdit(ui,"合并两边内容");
            await PressSave(ui,fake,writes+1,"Saving after explicit review did not succeed");
        } catch(Exception error){failure=error;}
        await CloseSaveUi(ui);
        if(failure!=null)throw failure;
        ui=await OpenSaveUi(65);
        try {
            SilentProgressEdit(ui,"已写入但响应丢失");
            fake.LoseNextDailyReply=true;
            await PressSave(ui,fake,fake.DailyWrites+1,"Could not confirm an interrupted guarded PUT");
            SilentProgressEdit(ui,"确认后继续编辑");
            await PressSave(ui,fake,fake.DailyWrites+1,"The saved version did not advance after recovery");
            SaveCheck(fake.Notes(65).Count==1 && SavedDay(fake,65,today)=="确认后继续编辑","PUT retry duplicated or dropped progress");
        } catch(Exception error){failure=error;}
        await CloseSaveUi(ui);
        if(failure!=null)throw failure;
        Console.WriteLine("PASS ordinary progress write precondition survives a date round trip and a lost PUT response.");
    }
    async Task TestConcurrentProgressBranches(ProgressSaveHttp fake) {
        const int taskId=69;
        string today=DateTime.Today.ToString("yyyy-MM-dd");
        string heading="<h3 data-tasktrace-team-merged=\"base\">每日进展 · "+today+"</h3><p>开头</p>";
        fake.Seed(taskId,heading+"<p>设备甲</p><p>结尾</p>"+FloatingTeamMarkerHtml("A",Environment.UserName));
        fake.Seed(taskId,heading+"<p>设备乙</p><p>结尾</p>"+FloatingTeamMarkerHtml("a",Environment.UserName));
        var notes=fake.Notes(taskId);
        notes.First()["created"]=notes.Last()["created"];
        var ui=await OpenSaveUi(taskId);
        Exception failure=null;
        try {
            string combined="开头\r\n设备甲\r\n设备乙\r\n结尾";
            var row=ProgressHistoryRows(taskId,notes).Single();
            var quote=ReferenceForDay(taskId,today,DateTime.Today.AddDays(1).ToString("yyyy-MM-dd"),notes);
            SaveCheck(Plain(ui.Editor.Html)==combined && Plain(quote.Html)==combined && quote.CommentIds.Count==2 &&
                row.Text.Contains(combined) && row.Text.Contains(ConcurrentProgressHint) && row.Html.Contains(ConcurrentProgressHint) &&
                ui.Feedback.Text.Contains(ConcurrentProgressHint),"Editor, history and quote disagree on the concurrent branches: "+ui.Feedback.Text);
            int attempts=fake.DailyAttempts;
            ui.Save.PerformClick();await Task.Delay(60);
            SaveCheck(fake.DailyAttempts==attempts,"Viewing a concurrent day must not publish an unreviewed merge");
            SilentProgressEdit(ui,"本地草稿");
            ui.Day.Value=DateTime.Today.AddDays(-1);
            await SaveUntil(()=>Plain(ui.Editor.Html)=="" && !ui.Editor.IsReadOnly,"Could not switch away from a branched draft");
            // Another sibling arrived while away. Its stable id sorts below
            // the same primary, so checking only the primary SHA would miss it.
            fake.Seed(taskId,heading+"<p>设备丙</p><p>结尾</p>"+FloatingTeamMarkerHtml("0",Environment.UserName));
            var sibling=notes.Last();
            sibling["created"]=notes.First()["created"];
            notes.Remove(sibling);notes.Insert(0,sibling);
            ui.Day.Value=DateTime.Today;
            await SaveUntil(()=>Plain(ui.Editor.Html)=="本地草稿" && !ui.Editor.IsReadOnly,"The local draft disappeared on branch arrival");
            ui.Save.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled,"Save did not finish after a new sibling arrived");
            SaveCheck(fake.DailyAttempts==attempts && ui.Feedback.Text.Contains("其他版本"),
                "An unseen sibling was silently absorbed by a stale draft");
            var review=SaveControls(ui.Dialog).OfType<Button>().Single(button=>button.Text=="核对最新进展");
            review.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled && review.Text=="查看历史进展","Could not review the new sibling");
            SaveCheck(Plain(ui.Editor.Html)=="本地草稿","Review discarded local input");
            SilentProgressEdit(ui,"核对后合并");
            await PressSave(ui,fake,fake.DailyWrites+1,"Concurrent day did not save against the raw primary revision");
            string stored=(string)notes.Last()["comment"];
            SaveCheck(notes.Count==4 && new HashSet<string>(TeamMergedIds(stored)).SetEquals(new[]{"base","0","A","a"}) &&
                MergedIds(stored).Count==3 && Plain(ProgressBody((string)DailyHistory(notes).Single()["comment"],taskId))=="核对后合并",
                "Saving did not absorb every reviewed stable revision");
        } catch(Exception error){failure=error;}
        await CloseSaveUi(ui);
        if(failure!=null)throw failure;
        Console.WriteLine("PASS same-author concurrent day protects a draft from a new sibling and saves once against the raw primary SHA.");
    }
    async Task TestProgressRefreshAfterSave(ProgressSaveHttp fake) {
        const int id=70;
        string today=DateTime.Today.ToString("yyyy-MM-dd");
        string heading="<h3>每日进展 · "+today+"</h3>";
        fake.Seed(id,heading+"<p>共同起点</p>"+FloatingTeamMarkerHtml("own-base",Environment.UserName));
        var ui=await OpenSaveUi(id);
        Exception failure=null;
        TaskCompletionSource<bool> release=null;
        try {
            var popup=await OpenPopout(ui.Dialog);
            var mirror=SaveControls(popup).OfType<ProgressHtmlEditor>().Single();
            var other=SaveControls(ui.Dialog).OfType<ProgressHtmlEditor>().Single(editor=>editor.AccessibleName.StartsWith("其他协作人员"));
            var history=SaveControls(ui.Dialog).OfType<Button>().Single(button=>button.Text=="查看历史进展");
            var failures=new List<string>();
            int writes=fake.DailyWrites;
            // Pause the actual read following the write. Neither editor may accept a
            // second draft until the save is confirmed and both views are current.
            release=fake.HeldHistory=new TaskCompletionSource<bool>();
            mirror.SimulateUserHtmlForTest("<p>分离编辑框首次提交</p>");
            ui.Save.PerformClick();
            await SaveUntil(()=>fake.DailyWrites==writes+1 && fake.HeldHistory==null,"Missing first post-save refresh");
            SaveCheck(ui.Editor.IsReadOnly && mirror.IsReadOnly,"The popout was writable during a save");
            fake.Seed(id,heading+"<p>成员刚刚提交</p>"+FloatingTeamMarkerHtml("peer","other-member"));
            var peer=fake.Notes(id).Last();
            release.SetResult(true);
            await SaveUntil(()=>ui.Save.Enabled,"The first post-save refresh did not return");
            if(!other.Visible || !other.IsReadOnly || !Plain(other.Html).Contains("成员刚刚提交"))
                failures.Add("A newly received member entry was absent from the same-day preview");
            if(Plain(ui.Editor.Html)!="分离编辑框首次提交" || Plain(mirror.Html)!=Plain(ui.Editor.Html) ||
                unsavedUpdateEditors.Last().IsDirty() || history.Text!="查看历史进展")
                failures.Add("A different author conflicted with or replaced saved local text");

            release=fake.HeldHistory=new TaskCompletionSource<bool>();
            SilentProgressEdit(ui,"原编辑框第二次提交");
            SaveControls(popup).OfType<Button>().Single(button=>button.Text=="保存").PerformClick();
            await SaveUntil(()=>fake.DailyWrites==writes+2 && fake.HeldHistory==null,"Missing second post-save refresh");
            fake.Notes(id).Remove(peer);
            // A previously offline device edited the same author's progress from
            // the common base. Its older timestamp leaves the primary SHA unchanged.
            fake.Seed(id,"<h3 data-tasktrace-team-merged=\"own-base\">每日进展 · "+today+"</h3><p>离线设备同时编辑</p>"+
                FloatingTeamMarkerHtml("sibling",Environment.UserName));
            fake.Notes(id).Last()["created"]=fake.Notes(id).First()["created"];
            SaveCheck(DailyHistory(fake.Notes(id)).Single() is ConcurrentProgress,"The fixture did not generate a real sibling");
            release.SetResult(true);
            await SaveUntil(()=>ui.Save.Enabled,"The second post-save refresh did not return");
            if(other.Visible || Plain(other.Html)!="")failures.Add("A removed member entry remained visible");
            if(history.Text!="核对最新进展" || !ui.Feedback.Text.Contains("已保存") || !ui.Feedback.Text.Contains("核对"))
                failures.Add("An unseen revision after committing was not disclosed: "+ui.Feedback.Text);
            if(Plain(mirror.Html)!="原编辑框第二次提交" || unsavedUpdateEditors.Last().IsDirty())
                failures.Add("A post-save refresh changed or dirtied the local editor");
            SaveCheck(failures.Count==0,String.Join("\r\n",failures));
            mirror.SimulateUserHtmlForTest("<p>下一份本地草稿</p>");
            int attempts=fake.DailyAttempts;
            ui.Save.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled,"Conflict guard did not return");
            SaveCheck(fake.DailyAttempts==attempts && Plain(ui.Editor.Html)=="下一份本地草稿" &&
                unsavedUpdateEditors.Last().IsDirty(),"A follow-up edit silently consumed an unseen sibling");
            history.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled && history.Text=="查看历史进展","Review did not finish");
            SaveCheck(Plain(mirror.Html)=="下一份本地草稿","Review lost the popout draft");
            mirror.SimulateUserHtmlForTest("<p>核对后确认</p>");
            await PressSave(ui,fake,writes+3,"Confirmed progress did not save");
            SaveCheck(history.Text=="查看历史进展" && SavedDay(fake,id,DateTime.Today)=="核对后确认" &&
                TeamMergedIds((string)fake.Notes(id).Last()["comment"]).Contains("sibling"),"Reviewed sibling missing from final save");
        } catch(Exception error){failure=error;}
        if(release!=null)release.TrySetResult(true);
        await CloseSaveUi(ui);
        if(failure!=null)throw failure;
        Console.WriteLine("PASS save refresh shows new and removed member progress and protects popout drafts from an unseen sibling.");
    }
    async Task TestReopenedProgress(ProgressSaveHttp fake) {
        const int id=71;
        string heading="<h3>每日进展 · "+DateTime.Today.ToString("yyyy-MM-dd")+"</h3>";
        fake.Seed(id,heading+"<p>原始内容</p>"+FloatingTeamMarkerHtml("first",Environment.UserName));
        var first=fake.Notes(id).Single();
        var ui=await OpenSaveUi(id);
        Exception failure=null;
        TaskCompletionSource<bool> release=null;
        try {
            var popup=await OpenPopout(ui.Dialog);
            var mirror=SaveControls(popup).OfType<ProgressHtmlEditor>().Single();
            var other=SaveControls(ui.Dialog).OfType<ProgressHtmlEditor>().Single(editor=>editor.AccessibleName.StartsWith("其他协作人员"));
            var history=SaveControls(ui.Dialog).OfType<Button>().Single(button=>button.Text=="查看历史进展");
            first["comment"]=heading+"<p>网页最新内容</p>"+FloatingTeamMarkerHtml("first",Environment.UserName);
            await EditProgress(id,"same window");
            await SaveUntil(()=>Plain(mirror.Html)=="网页最新内容","Double-clicking the open editor did not refresh its clean copy",1200);
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty(),"Refreshing a clean linked editor created an unsaved draft");

            // The re-open begins before a save and finishes after it. Its late
            // preview (including an attachment) must not replace newer content.
            using(var bitmap=new Bitmap(8,6))
            using(var stream=new MemoryStream()) {
                bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);
                fake.SeedAttachment(9701,stream.ToArray());
            }
            fake.Seed(id,heading+"<p>滞后的成员内容<img src=\"/api/v1/tasks/71/attachments/9701\"></p>"+FloatingTeamMarkerHtml("other","other-member"));
            var peer=fake.Notes(id).Last();
            release=fake.HeldDownload=new TaskCompletionSource<bool>();
            int reads=fake.HistoryReads;
            await EditProgress(id,"refresh 1");
            await SaveUntil(()=>fake.HeldDownload==null,"Reopening did not read a new member picture");
            await EditProgress(id,"refresh 2");
            SaveCheck(fake.HistoryReads==reads+1,"Reopening duplicated an in-flight refresh");
            peer["comment"]=heading+"<p>最新成员进展</p>"+FloatingTeamMarkerHtml("other","other-member");
            mirror.SimulateUserHtmlForTest("<p>保存时输入的新内容</p>");
            await PressSave(ui,fake,fake.DailyWrites+1,"Saving while a reopened preview loaded did not finish");
            release.SetResult(true);
            await Task.Delay(150);
            SaveCheck(Plain(other.Html).Contains("最新成员进展") && other.ImageCount==0 && Plain(mirror.Html)=="保存时输入的新内容" &&
                history.Text=="查看历史进展" && !unsavedUpdateEditors.Last().IsDirty(),"A late preview undid the save or showed a stale conflict");

            // A draft begun while the GET is pending must survive verbatim.
            release=fake.HeldHistory=new TaskCompletionSource<bool>();
            await EditProgress(id,"edit while loading");
            await SaveUntil(()=>fake.HeldHistory==null,"Missing requested refresh");
            mirror.SimulateUserHtmlForTest("<p>网络等待时的本地草稿</p>");
            var saved=fake.Notes(id).Last();
            saved["comment"]=((string)saved["comment"]).Replace("保存时输入的新内容","另一个窗口刚刚修改");
            peer["comment"]=heading+"<p>成员再次新增</p>"+FloatingTeamMarkerHtml("other","other-member");
            release.SetResult(true);
            await SaveUntil(()=>history.Text=="核对最新进展" && Plain(other.Html).Contains("成员再次新增"),
                "Reopening did not distinguish a same-author conflict from an independent peer update");
            SaveCheck(Plain(mirror.Html)=="网络等待时的本地草稿" && Plain(ui.Editor.Html)==Plain(mirror.Html) &&
                unsavedUpdateEditors.Last().IsDirty(),"An in-flight refresh replaced the unsaved linked draft");
        } catch(Exception error){failure=error;}
        if(release!=null)release.TrySetResult(true);
        await CloseSaveUi(ui);
        if(failure!=null)throw failure;
        Console.WriteLine("PASS explicit reactivation refreshes clean progress once, rejects late responses and protects new local drafts.");
    }
    async Task TestLateProgressBaseline(ProgressSaveHttp fake) {
        string heading=">每日进展 · "+DateTime.Today.ToString("yyyy-MM-dd")+"</h3>";
        foreach(int id in new[]{76,77}) {
            string fork="<h3 data-tasktrace-team-merged=\"base\""+heading;
            fake.Seed(id,fork+"<p>A1</p><p>B0</p>"+FloatingTeamMarkerHtml("a",Environment.UserName));
            fake.Seed(id,fork+"<p>A0</p><p>B1</p>"+FloatingTeamMarkerHtml("b",Environment.UserName));
            var ui=await OpenSaveUi(id);
            Exception failure=null;
            try {
                SaveCheck(Plain(ui.Editor.Html)=="A1\r\nB0\r\nA0\r\nB1","Expected both alternatives until the common base arrives");
                var history=SaveControls(ui.Dialog).OfType<Button>().Single(button=>button.Text=="查看历史进展");
                var popup=await OpenPopout(ui.Dialog);
                var mirror=SaveControls(popup).OfType<ProgressHtmlEditor>().Single();
                if(id==77) {
                    mirror.SimulateUserHtmlForTest("<p>同步前的草稿</p>");
                    ui.Day.Value=DateTime.Today.AddDays(-1);
                    await SaveUntil(()=>!ui.Editor.IsReadOnly && Plain(ui.Editor.Html)=="","Could not leave unmerged date");
                }
                fake.Seed(id,"<h3"+heading+"<p>A0</p><p>B0</p>"+FloatingTeamMarkerHtml("base",Environment.UserName));
                if(id==76) {
                    await EditProgress(id,"refresh clean");
                    await SaveUntil(()=>Plain(ui.Editor.Html)=="A1\r\nB1","Missing merged view after a delayed base");
                    SaveCheck(Plain(mirror.Html)==Plain(ui.Editor.Html) && !unsavedUpdateEditors.Last().IsDirty(),"Late base made a clean editor dirty");
                } else {
                    ui.Day.Value=DateTime.Today;
                    await SaveUntil(()=>!ui.Editor.IsReadOnly && Plain(ui.Editor.Html)=="同步前的草稿","Delayed base replaced the local draft");
                    SaveCheck(Plain(mirror.Html)==Plain(ui.Editor.Html) && history.Text=="核对最新进展" && unsavedUpdateEditors.Last().IsDirty(),"Unseen merge did not require review");
                }
            } catch(Exception error){failure=error;}
            await CloseSaveUi(ui);
            if(failure!=null)throw failure;
        }
        Console.WriteLine("PASS delayed common ancestor refreshes a clean day and protects a draft despite unchanged branch heads.");
    }
    async Task TestReviewRevertedDraft(ProgressSaveHttp fake) {
        const int id=72;
        string day=DateTime.Today.ToString("yyyy-MM-dd");
        string saved="<h3>每日进展 · "+day+"</h3><p>原文</p>"+FloatingTeamMarkerHtml("original",Environment.UserName);
        fake.Seed(id,saved);
        WriteDraftCache("progress",id,day,new ProgressDraft{Html="<p>已撤销的旧草稿</p>",BaseVersion=CommentDigest(saved)});
        var ui=await OpenSaveUi(id);
        Exception failure=null;
        try {
            var history=SaveControls(ui.Dialog).OfType<Button>().Single(button=>button.Text=="查看历史进展");
            SaveCheck(Plain(ui.Editor.Html)=="已撤销的旧草稿","Recovery fixture did not load the cached draft");
            fake.Notes(id).Single()["comment"]=saved.Replace("原文","其他设备的新版本");
            await EditProgress(id,"review fixture");
            await SaveUntil(()=>history.Text=="核对最新进展","Missing same-author conflict");
            SilentProgressEdit(ui,"原文");
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty(),"Reverting the draft did not clear dirty state");
            history.PerformClick();
            await SaveUntil(()=>ui.Save.Enabled && history.Text=="查看历史进展","Review did not complete");
            SaveCheck(Plain(ui.Editor.Html)=="其他设备的新版本" && !unsavedUpdateEditors.Last().IsDirty(),
                "Review restored the obsolete cached draft over the newer version");
            ui.Day.Value=DateTime.Today.AddDays(-1);
            await SaveUntil(()=>Plain(ui.Editor.Html)=="" && !ui.Editor.IsReadOnly,"Could not leave reviewed date");
            ui.Day.Value=DateTime.Today;
            await SaveUntil(()=>Plain(ui.Editor.Html)!="" && !ui.Editor.IsReadOnly,"Could not revisit reviewed date");
            SaveCheck(Plain(ui.Editor.Html)=="其他设备的新版本" && !unsavedUpdateEditors.Last().IsDirty(),
                "Switching dates revived a reverted recovery draft");
        } catch(Exception error){failure=error;}
        await CloseSaveUi(ui);
        if(failure!=null)throw failure;
        Console.WriteLine("PASS review and date switches respect a reverted recovery draft.");
    }
    async Task TestEditsDuringClose(ProgressSaveHttp fake) {
        foreach(int id in new[]{73,74,75}) {
            var ui=await OpenSaveUi(id);
            Exception failure=null;
            TaskCompletionSource<bool> release=null;
            try {
                var controls=SaveControls(ui.Dialog).ToList();
                var name=controls.OfType<TaskNameEditor>().Single();
                var description=controls.OfType<ProgressHtmlEditor>().Single(editor=>editor.AccessibleName.StartsWith("任务描述"));
                if(id==73) {
                    controls.OfType<Button>().Single(button=>button.Text=="查看/编辑任务描述").PerformClick();
                    var browser=(WebBrowser)description.Controls[0];
                    await SaveUntil(()=>browser.Document!=null && browser.Document.GetElementById("progress-editor")!=null,"Description did not open");
                }
                SilentProgressEdit(ui,"关闭时保存进展");
                int writes=fake.DailyWrites;
                release=fake.HeldHistory=new TaskCompletionSource<bool>();
                ui.Dialog.Close();
                await SaveUntil(()=>fake.DailyWrites==writes+1 && fake.HeldHistory==null,"Close did not reach the post-save read");
                if(id==73)SaveCheck(description.SimulateUserHtmlForTest("<p>关闭期间的新描述</p><img src='data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Wl6AAAAAElFTkSuQmCC'>"),"Description edit failed");
                if(id==74)name.Input.Text="关闭期间的新名称";
                release.SetResult(true);
                await SaveUntil(()=>ui.Lifetime.IsCompleted || ui.Save.Enabled,"Close did not finish saving");
                SaveCheck(fake.DailyWrites==writes+1 && SavedDay(fake,id,DateTime.Today)=="关闭时保存进展","Close lost or duplicated the saved progress");
                if(id==75)await SaveUntil(()=>ui.Lifetime.IsCompleted,"An unchanged window failed to close");
                else {
                    SaveCheck(!ui.Dialog.IsDisposed && unsavedUpdateEditors.Last().IsDirty(),"Closing discarded input made during a pending read");
                    SaveCheck(id==73?Plain(description.Html)=="关闭期间的新描述" && description.ImageCount==1:name.Input.Text=="关闭期间的新名称",
                        "Closing modified the new input");
                }
            } catch(Exception error){failure=error;}
            if(release!=null)release.TrySetResult(true);
            if(!ui.Lifetime.IsCompleted)await CloseSaveUi(ui);
            if(failure!=null)throw failure;
        }
        Console.WriteLine("PASS save-and-close keeps late description images and task names and closes clean editors.");
    }
    async Task TestGuardedProgressCreation(ProgressSaveHttp fake) {
        string heading="<h3>每日进展 · "+DateTime.Today.ToString("yyyy-MM-dd")+"</h3>";
        foreach(int taskId in new[]{67,68}) {
            bool shared=taskId==67;
            if(shared)fake.Seed(taskId,heading+"<p>原来的进展</p>"+FloatingTeamMarkerHtml("original-team-entry",Environment.UserName));
            if(shared){
                fake.Seed(taskId,heading+"<p>其他成员的旧记录</p>");
                fake.Notes(taskId).Last()["author"]=new Dictionary<string,object>{{"username","different-test-member"}};
            }
            var ui=await OpenSaveUi(taskId);
            Exception failure=null;
            try {
                if(shared)SaveCheck(Plain(ui.Editor.Html)=="原来的进展","Legacy member text was mixed into the current author's saved version");
                SilentProgressEdit(ui,"本机输入");
                string other=heading+"<p>其他窗口新增</p>"+FloatingTeamMarkerHtml(shared?"other-team-entry":"local-progress-other",Environment.UserName);
                fake.Seed(taskId,other);
                int writes=fake.DailyWrites,posts=fake.DailyPosts;
                ui.Save.PerformClick();
                await SaveUntil(()=>ui.Save.Enabled,"First-save check did not finish");
                var review=SaveControls(ui.Dialog).OfType<Button>().FirstOrDefault(button=>button.Text=="核对最新进展");
                SaveCheck(review!=null && fake.DailyWrites==writes && Plain(ui.Editor.Html)=="本机输入" &&
                    Convert.ToString(fake.Notes(taskId).Last()["comment"])==other,"First save or shared append lost an unseen revision: "+ui.Feedback.Text);
                review.PerformClick();
                await SaveUntil(()=>ui.Save.Enabled && review.Text=="查看历史进展","Failed to review the prior revision");
                SilentProgressEdit(ui,"核对后合并");
                await PressSave(ui,fake,writes+1,"Could not save reviewed progress");
                SaveCheck(fake.DailyPosts==posts+(shared?1:0) && Plain(ProgressBody(Convert.ToString(fake.Notes(taskId).Last()["comment"]),taskId))=="核对后合并",
                    "Incorrect update path after reviewing a concurrent first entry or shared revision");
            } catch(Exception error){failure=error;}
            await CloseSaveUi(ui);
            if(failure!=null)throw failure;
        }
        Console.WriteLine("PASS guarded first entry and shared append preserve unseen revisions until explicitly reviewed.");
    }
    async Task TestDisconnectedShare(ProgressSaveHttp fake) {
        fake.ShareOffline=true;
        try {
            var list=ReadShared(fake.Notes(69));
            list.Items.Add(new PendingItem{Id="unsent",Html="保留草稿",Priority=4});
            bool failed=false;
            try {await WriteShared(69,list);}
            catch(FloatingApiException error) {failed=error.Code==5033 && error.Message.Contains("teamData");}
            SaveCheck(failed && fake.OfflineAttempts==1 && list.Items.Count==1 && fake.Notes(69).Count==0,
                "Disconnected checklist was retried, lost the draft, or reported the wrong reason");
            failed=false;
            try {await SaveProgressComment(69,0,"<h3>每日进展</h3><p>offline</p>",true);}
            catch(FloatingApiException error) {failed=error.Code==5033 && error.Message.Contains("teamData");}
            SaveCheck(failed && fake.OfflineAttempts==2 && fake.Notes(69).Count==0,
                "Disconnected progress was retried or reported the wrong reason");
        } finally {fake.ShareOffline=false;}
        Console.WriteLine("PASS offline share preserves drafts and avoids repeated permission requests.");
    }
    async Task TestCloseOutstandingWithSave(ProgressSaveHttp fake) {
        const long id=44;
        fake.Notes(id).Clear();
        var lifetime=EditOutstanding(id,false,false);
        Form dialog=null;
        await SaveUntil(()=> {dialog=Application.OpenForms.Cast<Form>().FirstOrDefault(form=>form.Text=="遗留事项 · 所有日期共享");return dialog!=null;},
            "Save on close: editor did not open");
        var controls=SaveControls(dialog).ToList();
        var save=controls.OfType<Button>().Single(button=>button.Text=="添加一条");
        var input=controls.OfType<TextBox>().Single(box=>box.AccessibleName=="遗留事项内容");
        input.Text="关闭时只写入一次";
        int writes=fake.OutstandingWrites;
        var waiting=new TaskCompletionSource<bool>();fake.HeldHistory=waiting;
        fake.OutstandingResponse="{";
        dialog.Close();
        bool blocked=!save.Enabled && input.ReadOnly;
        save.PerformClick();
        waiting.SetResult(true);
        await SaveUntil(()=>lifetime.IsCompleted,"Save on close failed to finish");
        await lifetime;
        SaveCheck(blocked && dialog.IsDisposed && fake.OutstandingWrites==writes+1 &&
            Plain(ReadShared(fake.Notes(id)).Items.Single().Html)=="关闭时只写入一次" && !HasDraftCache("outstanding",id,"new"),
            "Close with Save raced another click, lost the input or left a draft");
        Console.WriteLine("PASS outstanding save on close reserves the editor immediately and confirms a single save after a truncated response.");
    }
    async Task TestOutstandingReceipts(ProgressSaveHttp fake) {
        const long taskId=44;
        fake.Notes(taskId).Clear();
        var list=ReadShared(fake.Notes(taskId));
        var row=new PendingItem{Id="receipt",Html="<p>新增</p>",Priority=7,NoteHtml="<p>正式备注</p>"};
        list.Items.Add(row);
        int writes=fake.OutstandingWrites;
        fake.OutstandingTransientFailures=1;
        fake.OutstandingResponse="lost";
        fake.AfterOutstandingCommit=delegate(Dictionary<string,object> result) {
            var copy=row.Copy();copy.Completion=40;
            result["comment"]=OutstandingListHtml(new[]{copy,new PendingItem{Id="other",Html="另一成员"}});
        };
        await WriteShared(taskId,list);
        SaveCheck(list.CommentId>0 && list.Items.Count==2 && list.Items[0].Completion==40 &&
            fake.OutstandingWrites==writes+1 && fake.Notes(taskId).Count==1,
            "A lost second response after creation was reported as a failure or rewrote a peer's progress");
        long id=list.CommentId;
        foreach(string reply in new[]{"{}","null","{","{\"id\":999999}","lost"}) {
            string note="<p>修改备注 "+(++writes)+"</p>";
            list.Items[0].NoteHtml=note;
            fake.OutstandingResponse=reply;
            fake.AfterOutstandingCommit=delegate(Dictionary<string,object> result) {
                var current=ReadShared(fake.Notes(taskId)).Items;
                current[0].Completion+=10;
                current[1].Html+="!";
                result["comment"]=OutstandingListHtml(current);
                if(reply=="lost")fake.FailNextHistory=true;
            };
            await WriteShared(taskId,list);
            SaveCheck(list.CommentId==id && fake.OutstandingWrites==writes+1 &&
                SameOutstandingList(list.Items,ReadShared(fake.Notes(taskId)).Items) &&
                list.OriginalItems[0].NoteHtml==note,"Missing or broken reply lost the saved edit or newer state: "+reply);
        }
        list.Items[0].NoteHtml="<p>我的修改</p>";
        fake.OutstandingResponse="{}";
        fake.AfterOutstandingCommit=delegate(Dictionary<string,object> result) {
            result["comment"]=Convert.ToString(result["comment"]).Replace("我的修改","其他成员的修改");
        };
        bool conflict=false;
        try {await WriteShared(taskId,list);} catch(Exception e){conflict=e.Message.Contains("其他窗口");}
        SaveCheck(conflict && fake.OutstandingWrites==writes+2 && list.Items[0].NoteHtml.Contains("我的修改") &&
            ReadShared(fake.Notes(taskId)).Items[0].NoteHtml.Contains("其他成员的修改"),
            "Matching only the item ID silently accepted a conflicting note");
        list=ReadShared(fake.Notes(taskId));
        list.Items.RemoveAt(0);
        fake.OutstandingTransientFailures=1;
        fake.OutstandingResponse="lost";
        await WriteShared(taskId,list);
        SaveCheck(list.Items.Count==1 && list.Items[0].Id=="other" && fake.OutstandingWrites==writes+3,
            "A committed removal was not confirmed after a retry");
        var stored=fake.Notes(taskId).Single();
        var prior=stored["comment"];
        list.Items[0].NoteHtml="<p>延迟提交</p>";
        fake.OutstandingResponse="lost";
        fake.AfterOutstandingCommit=delegate(Dictionary<string,object> result) {
            var delayed=result["comment"];result["comment"]=prior;
            fake.AfterOutstandingRead=delegate {result["comment"]=delayed;fake.RejectStaleRetry=true;};
        };
        await WriteShared(taskId,list);
        SaveCheck(!fake.RejectStaleRetry && fake.OutstandingWrites==writes+4 && list.Items[0].NoteHtml=="<p>延迟提交</p>",
            "A stale retry hid a delayed successful write");
        prior=stored["comment"];
        list.Items[0].NoteHtml="<p>超时后提交</p>";
        fake.OutstandingResponse="timeout";
        fake.AfterOutstandingCommit=delegate(Dictionary<string,object> result) {
            var delayed=result["comment"];result["comment"]=prior;
            fake.AfterOutstandingRead=delegate {result["comment"]=delayed;};
        };
        await WriteShared(taskId,list);
        SaveCheck(fake.OutstandingWrites==writes+5 && list.Items[0].NoteHtml=="<p>超时后提交</p>",
            "A timed out save was replayed instead of checking whether it finished");
        fake.StorePriority=delegate {var current=ReadShared(fake.Notes(taskId));current.Items[0].Priority=2;stored["comment"]=OutstandingListHtml(current.Items);};
        await SavePersonalPriority(taskId,2,"other");
        fake.StorePriority=delegate {};
        bool rejected=false;
        try{await SavePersonalPriority(taskId,1,"other");}catch(HttpRequestException){rejected=true;}
        SaveCheck(rejected && fake.PriorityAttempts==2,"Lost priority reply was blindly accepted or repeated");
        Console.WriteLine("PASS outstanding last-attempt receipts, concurrent edits, transient reads, malformed replies, delayed commits, priority and real conflicts.");
    }
    async Task TestListVersionConflict(ProgressSaveHttp fake) {
        var native=new PendingItem{Id="native-1",Html="本机新增",Priority=7};
        var web=new PendingItem{Id="web-1",Html="网页新增",Priority=5};
        var list=ReadShared(fake.Notes(64));list.Items.Add(native);
        fake.SimultaneousList=OutstandingListHtml(new[]{web})+"\r\n";
        fake.ExpireList=true;
        await WriteShared(64,list);
        SaveCheck(fake.Notes(64).Count==1 && fake.GuardedPuts==2 && list.Items.Count==2,
            "Two initial lists did not merge via 4097 or the session refresh lost the write precondition");
        list.Items.Single(item=>item.Id==native.Id).Done=true;
        web.NoteHtml="<p>网页刚刚填写的备注</p>";
        fake.SimultaneousList=OutstandingListHtml(new[]{web,native});
        await WriteShared(64,list);
        var current=ReadShared(fake.Notes(64));
        SaveCheck(fake.GuardedPuts==4 && current.Items.Single(item=>item.Id==native.Id).Done &&
            current.Items.Single(item=>item.Id==web.Id).NoteHtml.Contains("网页刚刚填写的备注"),
            "A concurrent update overwrote another item's note");
        list.Items.Single(item=>item.Id==native.Id).Html="本地改名";
        current.Items.Single(item=>item.Id==native.Id).Html="网页改名";
        fake.SimultaneousList=OutstandingListHtml(current.Items);
        bool rejected=false;
        try{await WriteShared(64,list);}catch(Exception error){rejected=error.Message.Contains("其他窗口");}
        SaveCheck(rejected && Convert.ToString(fake.Notes(64).Single()["comment"]).Contains("网页改名") &&
            list.Items.Single(item=>item.Id==native.Id).Html=="本地改名","A genuine same-field conflict overwrote one user's changes");
        Console.WriteLine("PASS concurrent initial and existing outstanding lists, exact version across login refresh, true conflict protects both edits.");
    }
    async Task TestDescriptionConflicts(ProgressSaveHttp fake) {
        var ui=await OpenSaveUi(81);
        Exception failure=null;Form preview=null;
        try {
            var controls=SaveControls(ui.Dialog).ToList();
            var toggle=controls.OfType<Button>().Single(button=>button.Text=="查看/编辑任务描述");
            var save=controls.OfType<Button>().Single(button=>button.Text=="保存任务描述");
            var cancel=controls.OfType<Button>().Single(button=>button.Text=="取消描述修改");
            var latest=controls.OfType<Button>().Single(button=>button.Text=="查看已保存描述");
            var editor=controls.OfType<ProgressHtmlEditor>().Single(box=>box.AccessibleName.StartsWith("任务描述"));
            toggle.PerformClick();
            await SaveUntil(()=>editor.Visible && Plain(editor.Html)=="原始描述" && ((WebBrowser)editor.Controls[0]).Document!=null,"Description did not open");
            SaveCheck(!latest.Visible && editor.SimulateUserHtmlForTest("<p>本机输入</p>"),"Description input failed");
            fake.PeerText="<p>网页最新描述</p>";
            save.PerformClick();
            await SaveUntil(()=>save.Enabled,"Stale description save remained blocked");
            SaveCheck(Plain(editor.Html)=="本机输入" && unsavedUpdateEditors.Last().IsDirty() && latest.Visible &&
                ui.Feedback.Text.Contains("网页最新描述") && fake.TextAttempts==1 && fake.TextWrites==0,"A stale description save overwrote or hid one version: "+ui.Feedback.Text);
            latest.PerformClick();
            await SaveUntil(()=>{preview=Application.OpenForms.Cast<Form>().FirstOrDefault(form=>form.Text=="已保存的任务描述");return preview!=null;},"Description comparison did not open");
            var readOnly=SaveControls(preview).OfType<ProgressHtmlEditor>().Single();
            await SaveUntil(()=>Plain(readOnly.Html)=="网页最新描述" && readOnly.IsReadOnly,"Latest description is missing or editable");
            preview.Close();preview=null;
            cancel.PerformClick();
            await SaveUntil(()=>cancel.Enabled && !latest.Visible,"Cancel did not exit the description conflict");
            toggle.PerformClick();
            SaveCheck(Plain(editor.Html)=="网页最新描述" && !unsavedUpdateEditors.Last().IsDirty(),"Cancel restored a stale version of the description");
            editor.SimulateUserHtmlForTest("<p>共同结论</p>");
            fake.PeerText="same";
            save.PerformClick();await SaveUntil(()=>save.Enabled,"Matching description save did not finish");
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty() && !latest.Visible && fake.TextAttempts==2 && fake.TextWrites==0,"Same description caused a conflict or duplicate save: "+ui.Feedback.Text);
            const string picture="<img src='data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Wl6AAAAAElFTkSuQmCC'>";
            editor.SimulateUserHtmlForTest("<p>新描述配图</p>"+picture);
            int uploads=fake.AttachmentWrites;
            fake.RejectText=true;
            save.PerformClick();await SaveUntil(()=>save.Enabled,"Description validation did not return");
            SaveCheck(unsavedUpdateEditors.Last().IsDirty() && !latest.Visible && fake.AttachmentWrites==uploads+1 && fake.TextWrites==0,"An ordinary validation failure was accepted or misreported");
            fake.LoseTextReply=true;
            save.PerformClick();await SaveUntil(()=>save.Enabled,"Lost response was not verified");
            SaveCheck(!unsavedUpdateEditors.Last().IsDirty() && fake.TextWrites==1 && fake.AttachmentWrites==uploads+1 &&
                editor.ImageCount==1 && Plain(editor.Html).Contains("新描述配图"),"Failed/lost description write discarded content or duplicated attachments: "+ui.Feedback.Text);
            Console.WriteLine("PASS native task description: guarded 422 conflict and read-only preview, cancel to latest, identical change, validation and lost response without duplicate upload.");
        } catch(Exception error){failure=error;}
        if(preview!=null)preview.Close();
        await CloseSaveUi(ui);
        if(failure!=null)throw failure;
    }
    async Task DriveSubtaskRename(ProgressSaveHttp fake) {
        Form dialog=null;
        await SaveUntil(()=>{dialog=Application.OpenForms.Cast<Form>().FirstOrDefault(form=>form.Text=="子任务 · 父任务验收");return dialog!=null;},"Subtask editor did not open");
        try{
            var controls=SaveControls(dialog).ToList();
            var input=controls.OfType<TextBox>().Single(box=>box.AccessibleName=="修改子任务名称");
            var save=controls.OfType<Button>().Single(button=>button.Text=="保存名称");
            var list=controls.OfType<ListView>().Single();
            var feedback=dialog.Controls.OfType<Label>().Single();
            list.Items[0].Selected=true;
            await SaveUntil(()=>save.Enabled && input.Text==fake.ChildTitle,"Selecting child did not populate the name");
            var title=controls.OfType<TextBox>().Single(box=>box.AccessibleName=="新子任务名称");
            var description=controls.OfType<TextBox>().Single(box=>box.AccessibleName=="任务描述");
            var priority=controls.OfType<ComboBox>().Single(box=>box.AccessibleName=="新子任务优先级");
            var add=controls.OfType<Button>().Single(button=>button.Text=="添加子任务");
            SaveCheck(description.CanFocus && !description.ReadOnly && description.Multiline && description.AcceptsReturn && description.Text=="" &&
                description.PointToScreen(Point.Empty).Y>Math.Max(input.PointToScreen(Point.Empty).Y,title.PointToScreen(Point.Empty).Y),
                "New description must be a separate, bottom multiline field");
            title.Text="有描述的新任务";priority.SelectedIndex=3;
            description.Focus();
            SaveCheck(description.Focused,"Description cannot receive keyboard input");
            description.SelectedText="初稿";
            dialog.Size=dialog.MinimumSize;
            SaveCheck(description.Height>=description.Font.Height*3 && description.Width>=title.Width &&
                description.PointToScreen(new Point(description.Width,0)).X<=list.PointToScreen(Point.Empty).X,
                "Description covered by the child list or clipped at minimum window size");
            input.Text="本机子任务名";fake.PeerText="其他人保存的子任务名";
            int writes=fake.TextWrites,attempts=fake.TextAttempts;
            save.PerformClick();
            await SaveUntil(()=>input.Enabled,"Failed child rename did not unfreeze input");
            SaveCheck(fake.TextAttempts==attempts+1 && fake.TextWrites==writes && input.Text=="本机子任务名" && feedback.Text.Contains(fake.ChildTitle),"Child rename conflict hid or overwrote another title: "+feedback.Text);
            input.Text=fake.ChildTitle;
            save.PerformClick();
            await SaveUntil(()=>input.Enabled && input.Text=="","Reconciled rename did not reload");
            SaveCheck(list.Items[0].Text==fake.ChildTitle && fake.TextAttempts==attempts+1 && fake.TextWrites==writes,"Matching child title was rewritten");
            Console.WriteLine("PASS native subtask rename keeps local input and shows the saved name on a racing PATCH, then accepts an identical value without writing.");
            SaveCheck(description.Text=="初稿" && title.Text=="有描述的新任务","Rename lost the new task draft");
            add.PerformClick();await SaveUntil(()=>add.Enabled,"Failed create remained blocked");
            SaveCheck(description.Enabled && description.Text=="初稿" && title.Text=="有描述的新任务" && priority.SelectedIndex==3,"Failed create cleared the draft");
            description.Text="验证 <示例> & 输入\r\n\r\n第二行";
            add.PerformClick();await SaveUntil(()=>add.Enabled,"Second rejected create remained blocked");
            add.PerformClick();await SaveUntil(()=>add.Enabled,"Retry remained blocked");
            SaveCheck(fake.NewChildren.Count==3 && fake.ChildRequestKeys[0]!=fake.ChildRequestKeys[1] && fake.ChildRequestKeys[1]==fake.ChildRequestKeys[2],
                "Creation retries did not account for an edited description");
            var sent=fake.NewChildren.Last();
            SaveCheck((string)sent["title"]=="有描述的新任务" && Convert.ToInt64(sent["parent_task_id"])==82 &&
                Convert.ToInt32(sent["priority"])==ApiPriority(3) && (string)sent["description"]=="<p>验证 &lt;示例&gt; &amp; 输入<br><br>第二行</p>" &&
                description.Text=="" && title.Text=="" && list.Items.Count==2,"Description was not saved with the right task or cleared on success");
            title.Text="无描述的新任务";add.PerformClick();await SaveUntil(()=>add.Enabled,"Title-only create remained blocked");
            SaveCheck(list.Items.Count==3 && String.IsNullOrEmpty((string)fake.NewChildren.Last()["description"]),"Description leaked into next task");
            Console.WriteLine("PASS native subtask description: independent of rename, multiline escaping, retained input, safe retries and title-only creation.");
        }finally{dialog.Close();}
    }
    async Task TestSubtaskRename(ProgressSaveHttp fake) {
        toolbar=new FlowLayoutPanel();Controls.Add(toolbar);
        var parent=tasks.Nodes.Add("父任务验收");parent.Tag=82L;tasks.SelectedNode=parent;
        var driver=DriveSubtaskRename(fake);
        await ShowSubtasks();
        timer.Stop();
        await driver;
        parent.Remove();
    }
    internal static int RunProgressSaveFixture(string directory,bool baseline) {
        int code=0;Application.EnableVisualStyles();Application.SetCompatibleTextRenderingDefault(false);
        using(var fake=new ProgressSaveHttp())
        using(var host=new FloatingWindow(directory,fake)) {
            host.Shown+=async delegate {
                try {
                    await host.TestProgressSaveButtons(fake,baseline);
                    if(!baseline)await host.TestOutstandingFromTaskWindow(fake);
                    if(!baseline)await host.TestProgressPopout(fake);
                    if(!baseline)await host.TestOutstandingUploadFailure(fake);
                    if(!baseline)await host.TestWebOutstandingNotes(fake);
                    if(!baseline)await host.TestOutstandingBodyConflict(fake,true);
                    if(!baseline)await host.TestOutstandingBodyConflict(fake,false);
                    if(!baseline)await host.TestBoundedSaveRecovery(fake);
                    if(!baseline)await host.TestFirstProgressAttempt(fake);
                    if(!baseline)await host.TestEditorContentSafety(fake);
                    if(!baseline)await host.TestListVersionConflict(fake);
                    if(!baseline)await host.TestOutstandingReceipts(fake);
                    if(!baseline)await host.TestCloseOutstandingWithSave(fake);
                    if(!baseline)await host.TestDisconnectedShare(fake);
                    if(!baseline)await host.TestProgressRetryReceipts(fake);
                    if(!baseline)await host.TestProtectedProgressUpdate(fake);
                    if(!baseline)await host.TestGuardedProgressCreation(fake);
                    if(!baseline)await host.TestConcurrentProgressBranches(fake);
                    if(!baseline)await host.TestProgressRefreshAfterSave(fake);
                    if(!baseline)await host.TestReopenedProgress(fake);
                    if(!baseline)await host.TestLateProgressBaseline(fake);
                    if(!baseline)await host.TestReviewRevertedDraft(fake);
                    if(!baseline)await host.TestEditsDuringClose(fake);
                    if(!baseline)await host.TestDescriptionConflicts(fake);
                    if(!baseline)await host.TestSubtaskRename(fake);
                }
                catch(Exception error){code=1;Console.Error.WriteLine(error);}
                finally{host.Close();}
            };
            Application.Run(host);
        }
        return code;
    }
}
internal static class FloatingProgressSaveTests {
    [STAThread] static int Main(string[] args) {
        return FloatingWindow.RunProgressSaveFixture(AppDomain.CurrentDomain.BaseDirectory,args.Contains("--previous-getter"));
    }
}
'@
$harness=Join-Path $testRoot 'ProgressSaveHarness.cs'
[IO.File]::WriteAllText($harness,$source,[Text.UTF8Encoding]::new($true))
$compiler=Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
$copiedSources=Join-Path $testRoot 'sources'
[void][IO.Directory]::CreateDirectory($copiedSources)
foreach($file in Get-ChildItem -LiteralPath $PSScriptRoot -Filter 'Floating*.cs') {
    [IO.File]::WriteAllText((Join-Path $copiedSources $file.Name),[IO.File]::ReadAllText($file.FullName),[Text.UTF8Encoding]::new($true))
}
# Exercise the real cache delegate in the isolated editor without using the system clipboard.
$interactionSource=Join-Path $copiedSources 'FloatingInteractions.cs'
$interactionText=[IO.File]::ReadAllText($interactionSource)
$saveOnClose='var choice=MessageBox\.Show\(dialog,"当前遗留事项尚未保存[^\n]*'
if([regex]::Matches($interactionText,$saveOnClose).Count -ne 1){throw 'Could not locate outstanding save-on-close prompt.'}
$interactionText=[regex]::Replace($interactionText,$saveOnClose,'var choice=DialogResult.Yes;')
$interactionText=[regex]::Replace($interactionText,'MessageBox\.Show\(dialog,feedback\.Text\+[^\n]*"遗留事项保存未完成"[^\n]*','throw new Exception(feedback.Text);')
$cacheMarker='                Action discardOutstandingChanges=delegate{'
if(!$interactionText.Contains($cacheMarker)){throw 'Outstanding draft cache fixture could not locate the editor.'}
$cacheHook='                replaceDraftPictures=delegate(List<PastedImage> values){pictures=values;cacheOutstanding();};'
[IO.File]::WriteAllText($interactionSource,$interactionText.Replace($cacheMarker,$cacheHook+[char]10+$cacheMarker),[Text.UTF8Encoding]::new($true))
$windowSource=Join-Path $copiedSources 'FloatingWindow.cs'
$windowText=[IO.File]::ReadAllText($windowSource).Replace([string][char]13,'')
$displayPattern='            dialog.Show();'+[char]10+'            dialog.Activate();'
if(!$windowText.Contains($displayPattern)){throw 'Hidden test dialog instrumentation could not find ShowEditorWindowAsync.'}
$windowText=$windowText.Replace($displayPattern,'            dialog.Opacity=0;dialog.ShowInTaskbar=false;dialog.Show();')
$windowText=$windowText.Replace('showChildren(parent);dialog.ShowDialog(this);','showChildren(parent);dialog.Opacity=0;dialog.ShowDialog(this);')
# Answer only the save-on-close prompt in the hidden test copy.
$closePattern='var choice=MessageBox\.Show\(dialog,unsavedText\+[^\n]*'
if([regex]::Matches($windowText,$closePattern).Count -ne 1){throw 'Could not locate progress save-on-close prompt.'}
$windowText=[regex]::Replace($windowText,$closePattern,'var choice=DialogResult.Yes;')
[IO.File]::WriteAllText($windowSource,$windowText,[Text.UTF8Encoding]::new($true))
# Keep the review dialog off screen and confirm through its real button.
$historySource=Join-Path $copiedSources 'FloatingProgressReferences.cs'
$historyText=[IO.File]::ReadAllText($historySource)
$reviewPattern='actions.Controls.Add(accept);layout.Controls.Add(actions,0,2);dialog.CancelButton=cancel;'
$reviewHook=$reviewPattern+'dialog.Opacity=0;dialog.Shown+=delegate{dialog.BeginInvoke(new Action(accept.PerformClick));};'
if(!$historyText.Contains($reviewPattern)){throw 'Could not find progress review dialog.'}
[IO.File]::WriteAllText($historySource,$historyText.Replace($reviewPattern,$reviewHook),[Text.UTF8Encoding]::new($true))
$popoutSource=Join-Path $copiedSources 'FloatingEditorPopout.cs'
$popoutText=[IO.File]::ReadAllText($popoutSource)
if(!$popoutText.Contains('        window.Show(owner);')){throw 'Hidden popout instrumentation could not find modeless Show.'}
$popoutText=$popoutText.Replace('        window.Show(owner);','        window.Opacity=0;window.ShowInTaskbar=false;window.Show(owner);')
[IO.File]::WriteAllText($popoutSource,$popoutText,[Text.UTF8Encoding]::new($true))
function Build-ProgressFixture([string]$Binary) {
    $sources=@(Get-ChildItem -LiteralPath $copiedSources -Filter 'Floating*.cs' | ForEach-Object FullName)
    & $compiler /nologo /target:exe /platform:x64 /optimize+ /main:FloatingProgressSaveTests /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Net.Http.dll /reference:System.Web.Extensions.dll /reference:System.Web.dll ('/out:'+$Binary) @sources $harness
    if($LASTEXITCODE -ne 0){throw 'Progress-save fixture compilation failed.'}
}
function Run-ProgressFixture([string]$Binary,[bool]$PreviousGetter) {
    $prefix=if($PreviousGetter){'previous-getter'}else{'current'}
    $stdout=Join-Path $testRoot ($prefix+'-results.txt')
    $stderr=Join-Path $testRoot ($prefix+'-errors.txt')
    $start=@{FilePath=$Binary;WindowStyle='Hidden';PassThru=$true;RedirectStandardOutput=$stdout;RedirectStandardError=$stderr}
    if($PreviousGetter){$start.ArgumentList='--previous-getter'}
    $process=Start-Process @start
    if(!$process.WaitForExit(90000)){$process.Kill();throw 'Progress-save fixtures timed out.'}
    $process.WaitForExit();$process.Refresh()
    $out=[IO.File]::ReadAllText($stdout);$errors=[IO.File]::ReadAllText($stderr)
    if($PreviousGetter) {
        if(!$errors.Contains('MISSED_EVENT_SAVE_NOT_SENT')){Write-Output $out;Write-Output $errors;throw 'Previous-getter baseline did not reproduce the missed-event save failure.'}
        Write-Output 'PASS previous getter fails at MISSED_EVENT_SAVE_NOT_SENT without modifying production files.'
    } else {
        Write-Output $out
        if($errors.Length -gt 0 -or $process.ExitCode){Write-Output $errors;throw ('Progress-save fixtures failed: '+$process.ExitCode)}
    }
}
$binary=Join-Path $testRoot 'ProgressSaveTests.exe'
Build-ProgressFixture $binary
Run-ProgressFixture $binary $false
if($VerifyPreviousGetter) {
    $editorSource=Join-Path $copiedSources 'FloatingProgressEditor.cs'
    $text=[IO.File]::ReadAllText($editorSource)
    $pattern='public int ChangeVersion \{ get \{ [^\r\n]+ \} \}'
    $matches=[regex]::Matches($text,$pattern)
    if($matches.Count -ne 1){throw 'Previous getter instrumentation could not find the isolated editor property.'}
    $text=[regex]::Replace($text,$pattern,'public int ChangeVersion { get { if(changeTimer.Enabled)NotifyChanged();return changeVersion; } }')
    [IO.File]::WriteAllText($editorSource,$text,[Text.UTF8Encoding]::new($true))
    $oldBinary=Join-Path $testRoot 'PreviousGetterSaveTests.exe'
    Build-ProgressFixture $oldBinary
    Run-ProgressFixture $oldBinary $true
}
Write-Output ('Results: '+$testRoot)
