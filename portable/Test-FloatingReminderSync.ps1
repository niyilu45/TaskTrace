param([string]$OutputDirectory = '.local-build/floating-reminder-sync')
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
$build = [IO.Path]::GetFullPath((Join-Path $repo '.local-build')).TrimEnd('\') + '\'
$output = [IO.Path]::GetFullPath((Join-Path $repo $OutputDirectory))
if (!$output.StartsWith($build, [StringComparison]::OrdinalIgnoreCase)) { throw 'Tests must remain inside .local-build.' }
$testRoot = Join-Path $output ([Guid]::NewGuid().ToString('N'))
[void][IO.Directory]::CreateDirectory($testRoot)
# In-memory task and checklist. No UI, local service, installed workspace or user data.
$source = @'
using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Net;
using System.Net.Http;
using System.Threading;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows.Forms;

internal sealed partial class FloatingWindow {
    internal FloatingWindow(HttpMessageHandler handler) {
        root=data=AppDomain.CurrentDomain.BaseDirectory;url="http://127.0.0.1:1";
        http.Dispose();http=new HttpClient(handler);token="test";undoRecording=false;
        reminderState=new ReminderState();selfTest=true;
    }
    internal sealed class ReminderApi : HttpMessageHandler {
        internal string Html,ConcurrentHtml;
        internal object Reminders=new object[0];
        internal int ChecklistWrites,TaskWrites;
        internal bool RejectDismissal;
        readonly JavaScriptSerializer codec=new JavaScriptSerializer();
        HttpResponseMessage Reply(object obj,HttpStatusCode status=HttpStatusCode.OK) {
            return new HttpResponseMessage(status){Content=new StringContent(codec.Serialize(obj))};
        }
        protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request,CancellationToken token) {
            string path=request.Method.Method+" "+request.RequestUri.AbsolutePath;
            if(path=="GET /api/v2/tasks")return Reply(new{items=new[]{new{id=1,title="test",comment_count=1,reminders=Reminders}},total_pages=1});
            if(path=="GET /api/v2/tasks/1")return Reply(new{id=1,reminders=Reminders});
            if(path=="GET /api/v2/tasks/1/comments")return Reply(new{items=new[]{new{id=2,comment=Html}},total_pages=1});
            if(path=="PUT /api/v2/tasks/1/comments/2") {
                if(RejectDismissal)return Reply(new{},HttpStatusCode.Forbidden);
                if(ConcurrentHtml!=null){Html=ConcurrentHtml;ConcurrentHtml=null;}
                if(request.Headers.GetValues("X-TaskTrace-Comment-SHA256").Single()!=CommentDigest(Html))
                    return Reply(new{code=4097},HttpStatusCode.Conflict);
                Html=(string)codec.Deserialize<Dictionary<string,object>>(await request.Content.ReadAsStringAsync())["comment"];
                ChecklistWrites++;return Reply(new{id=2,comment=Html});
            }
            if(path=="PATCH /api/v2/tasks/1") {
                var ops=codec.Deserialize<Dictionary<string,object>[]>(await request.Content.ReadAsStringAsync());
                Require(ops.Length==2 && (string)ops[0]["op"]=="test" && (string)ops[1]["op"]=="replace" &&
                    ops.All(op=>(string)op["path"]=="/reminders") && codec.Serialize(ops[0]["value"])==codec.Serialize(Reminders),
                    "Missing or normalized task precondition");
                TaskWrites++;Reminders=ops[1]["value"];return Reply(new{id=1,reminders=Reminders});
            }
            throw new Exception("Unexpected request "+path);
        }
    }
    const string At="2035-01-01T09:00:00Z";
    const string Weekly="{\"weekdays\":[1,5],\"startDate\":\"2035-01-01\",\"endDate\":\"2035-02-28\",\"time\":\"09:00\",\"times\":{\"5\":\"17:15\"}}";
    const string Web="{ \"times\":{\"5\":\"17:15\",\"1\":\"09:00\"}, \"time\":\"09:00\",\"endDate\":\"2035-02-28\",\"startDate\":\"2035-01-01\",\"weekdays\":[5,1,5]}";
    static PendingItem Item(string rule=null,string at=At) {
        return new PendingItem{Id="i",Html="<p>item</p>",ReminderAt=at,RepeatRule=rule};
    }
    static Dictionary<string,object> TaskAlarm(string rule=null,string at=At) {
        return new Dictionary<string,object>{{"reminder",at},{"repeat_rule",rule},{"relative_to",""},{"relative_period",0}};
    }
    static void Require(bool ok,string message){if(!ok)throw new Exception(message);}
    async Task Equivalent(ReminderApi api) {
        var before=Item(Weekly);
        var mobile=Item(Web,"2035-01-01T17:00:00+08:00");
        Require(SameOutstandingReminder(before,mobile),"Equivalent weekdays, default overrides and offsets compared by raw encoding");
        Require(TaskReminderKey(TaskAlarm(Weekly))==TaskReminderKey(TaskAlarm(Web)),"Task retries compare raw JSON");
        var other=Web.Replace("17:15","17:16");
        foreach(var changed in new[]{other,Web.Replace("02-28","02-27"),Web.Replace("{ ", "{ \"version\":2, "),
            Web.Replace("[5,1,5]","[5,\"1\",5]"),"invalid","",null})
            Require(!SameOutstandingReminder(before,Item(changed)),"Changed or unsupported rule was silently normalized");
        api.Html=OutstandingListHtml(new[]{mobile});
        int writes=api.ChecklistWrites;
        await SaveOutstandingReminder(1,Item(),At,Weekly);
        Require(writes==api.ChecklistWrites,"Equivalent save rewrote the checklist");
    }
    async Task Mirror(ReminderApi api) {
        var due=DateTimeOffset.Parse(At);
        var shared=new SharedList{Items=new List<PendingItem>{Item(Web)}};
        var task=new Dictionary<string,object>{{"title","task"},{"reminders",new[]{TaskAlarm(Weekly)}}};
        Require(DirectTaskReminderCount(task,shared)==0,"Equivalent mirror shown as another task alarm");
        var pending=new ReminderTarget{TaskId=1,ItemId="i",Due=due,RawRepeatRule=Web};
        var tasksById=new Dictionary<long,Dictionary<string,object>>{{1,task}};
        try {
            UpdateReminderTargets(tasksById,new List<ReminderTarget>{pending});
            Require(repeatingReminderTargets.Count==1,"Equivalent mirror bypassed dismissal");
            ExpandRepeatingReminderTargets(new DateTimeOffset(new DateTime(2035,1,1,10,0,0)));
            var original=reminderTargets.Values.Single();
            reminderState.SnoozedUntil[original.Key]=ReminderStamp(original.Due.AddMinutes(20));
            SaveReminderState();reminderState=json.Deserialize<ReminderState>(File.ReadAllText(ReminderStatePath));
            pending.RawRepeatRule=Weekly;
            UpdateReminderTargets(tasksById,new List<ReminderTarget>{pending});
            Require(reminderTargets.ContainsKey(original.Key) && reminderState.SnoozedUntil.ContainsKey(original.Key),"Re-encoding lost delayed occurrence");
            reminderState.SnoozedUntil.Clear();reminderState.Dismissed[original.Key]=ReminderStamp(original.Due);
            await DeleteReminderTarget(original);
            ExpandRepeatingReminderTargets(original.Due.AddDays(4));
            Require(reminderTargets.Count==1 && !reminderState.Dismissed.ContainsKey(reminderTargets.Values.Single().Key),"Dismissal suppressed Friday");
        } finally {reminderTargets.Clear();repeatingReminderTargets.Clear();reminderState=new ReminderState();}
    }
    async Task Relative(ReminderApi api) {
        var relative=TaskAlarm();relative["relative_to"]="due_date";
        var absolute=TaskAlarm();api.Reminders=new[]{relative,absolute};
        var task=await Api("GET","/tasks/1",null);task["title"]="test";
        var shared=new SharedList{Items=new List<PendingItem>{Item()}};
        Require(DirectTaskReminderCount(task,shared)==1,"Relative reminder was mistaken for the old absolute mirror");
        var due=DateTimeOffset.Parse(At);
        var tasksById=new Dictionary<long,Dictionary<string,object>>{{1,task}};
        UpdateReminderTargets(tasksById,new List<ReminderTarget>{new ReminderTarget{TaskId=1,ItemId="i",Due=due}});
        Require(reminderTargets.Count==2,"Relative reminder was hidden by the checklist alarm");
        var popup=reminderTargets.Values.Single(target=>target.ItemId==null);
        api.Reminders=new[]{absolute};
        int writes=api.TaskWrites;
        await DeleteReminderTarget(popup);
        Require(api.TaskWrites==writes,"Stale relative popup removed a new absolute alarm");
        api.Reminders=new[]{relative};
        await DeleteReminderTarget(new ReminderTarget{TaskId=1,Due=due});
        Require(api.TaskWrites==writes,"Stale absolute popup removed a new relative alarm");
        await DeleteReminderTarget(popup);
        Require(api.TaskWrites==writes+1,"Dismissal missed the original relative alarm");
    }
    async Task DelayedRefresh(ReminderApi api) {
        var original=Item(null,ReminderStamp(DateTimeOffset.UtcNow.AddDays(1)));
        api.Html=OutstandingListHtml(new[]{original});api.Reminders=new object[0];
        autoRefreshDatabaseVersionKnown=true;autoRefreshDatabaseVersion=11;
        InvalidateReminderSnapshot();await RefreshReminderSnapshot();
        var key=reminderTargets.Values.Single().Key;
        reminderState.SnoozedUntil[key]=ReminderStamp(DateTimeOffset.UtcNow.AddDays(2));
        var edited=original.Copy();edited.ReminderAt=ReminderStamp(DateTimeOffset.UtcNow.AddDays(3));
        api.Html=OutstandingListHtml(new[]{edited});autoRefreshDatabaseVersion++;
        using(var popup=new Form()) {
            activeReminderKey=key;reminderPopup=popup;
            try {
                await RefreshReminderSnapshot();
                Require(popup.IsDisposed && !reminderTargets.ContainsKey(key) && !reminderState.SnoozedUntil.ContainsKey(key) &&
                    reminderTargets.Count==1 && SameReminderTime(edited.ReminderAt,reminderTargets.Values.Single().Due),
                    "A known change did not retire the old popup and its snooze");
            } finally {activeReminderKey=null;reminderPopup=null;}
        }
    }
    async Task DismissRetry(ReminderApi api) {
        api.Html=OutstandingListHtml(new[]{Item(null,ReminderStamp(DateTimeOffset.UtcNow.AddDays(1)))});
        api.Reminders=new object[0];autoRefreshDatabaseVersionKnown=true;autoRefreshDatabaseVersion=10;
        InvalidateReminderSnapshot();await RefreshReminderSnapshot();
        var target=reminderTargets.Values.Single();
        reminderState.Dismissed[target.Key]=ReminderStamp(target.Due);
        int writes=api.ChecklistWrites;api.RejectDismissal=true;
        try {
            await PollReminders();
            Require(reminderState.Dismissed.ContainsKey(target.Key) && writes==api.ChecklistWrites,"A failed dismissal was forgotten");
        } finally {api.RejectDismissal=false;}
        await PollReminders();
        for(int i=0;dismissedReminderCleanupRunning && i<100;i++)await Task.Delay(10);
        Require(!reminderState.Dismissed.ContainsKey(target.Key) && !reminderTargets.ContainsKey(target.Key) && writes+1==api.ChecklistWrites,
            "Failed deletion did not retry on an unchanged database");
    }
    async Task PreciseTime(ReminderApi api) {
        const string first="2035-01-01T09:00:00.999999999Z",later="2035-01-01T09:00:01Z";
        const string equivalent="2035-01-01T17:00:00.9999999990+08:00";
        Require(SameOutstandingReminder(Item(null,first),Item(null,equivalent)) &&
            !SameOutstandingReminder(Item(null,first),Item(null,later)),"Fractional seconds rounded across a second boundary");
        api.Html=OutstandingListHtml(new[]{Item(null,first)});
        api.Reminders=new[]{TaskAlarm(null,equivalent),TaskAlarm(null,later)};
        InvalidateReminderSnapshot();await RefreshReminderSnapshot();
        var popup=reminderTargets.Values.Single(target=>target.ItemId=="i");
        Require(reminderTargets.Count==2,"High precision mirror comparison hid a different task alarm");
        api.Html=OutstandingListHtml(new[]{Item(null,later)});
        int writes=api.ChecklistWrites,patches=api.TaskWrites;
        await DeleteReminderTarget(popup);
        Require(writes==api.ChecklistWrites && patches==api.TaskWrites,"Rounded popup removed a different instant");
        api.Html=OutstandingListHtml(new[]{Item(null,equivalent)});
        await DeleteReminderTarget(popup);
        var left=TaskReminderValues(await Api("GET","/tasks/1",null));
        Require(writes+1==api.ChecklistWrites && patches+1==api.TaskWrites && left.Count==1 &&
            (string)left.Single()["reminder"]==later,"Dismissal did not remove just the precise original and its mirror");
    }
    async Task UnknownRule(ReminderApi api) {
        var future=Item(Web.Replace("{ ", "{ \"version\":2, "));
        api.Html=OutstandingListHtml(new[]{future});api.Reminders=new object[0];
        int writes=api.ChecklistWrites;bool refused=false;
        try{await SaveOutstandingReminder(1,future,"2035-01-01T10:00:00Z");}
        catch(Exception){refused=true;}
        Require(refused && api.ChecklistWrites==writes,"Unsupported schedule was replaced by a one-time alarm");
    }
    async Task StalePopup(ReminderApi api) {
        var ms=DateTimeOffset.Parse("2035-01-01T09:00:00.125Z");
        Require(ReminderMomentKey(ms)=="20350101090000125" && ReminderMomentKey(ms.AddTicks(1))!=ReminderMomentKey(ms),
            "Saved snooze keys changed or distinct instants collided");
        var due=DateTimeOffset.Parse(At);
        int writes=api.ChecklistWrites;
        foreach(var updated in new[]{Item(Weekly),Item(null,null),Item(null,"2035-01-01T09:00:00.125Z")}) {
            api.Html=OutstandingListHtml(new[]{updated});
            await DeleteReminderTarget(new ReminderTarget{TaskId=1,ItemId="i",Due=due});
            Require(api.ChecklistWrites==writes,"Old popup cleared a changed or already dismissed reminder");
        }
        api.Reminders=new[]{TaskAlarm(null,"2035-01-01T09:00:00.125Z")};
        int taskWrites=api.TaskWrites;
        await DeleteReminderTarget(new ReminderTarget{TaskId=1,Due=due});
        Require(api.TaskWrites==taskWrites,"Old popup removed a rescheduled task alarm");
    }
    async Task RetryNote(ReminderApi api) {
        var original=Item(Weekly);var edited=Item(Web);edited.NoteHtml="<p>teammate</p>";
        api.Html=OutstandingListHtml(new[]{original});api.ConcurrentHtml=OutstandingListHtml(new[]{edited});
        string other=Weekly.Replace("17:15","17:16");
        api.Reminders=new[]{TaskAlarm(Web),TaskAlarm(other)};
        int writes=api.ChecklistWrites,patches=api.TaskWrites;
        Require(await SaveOutstandingReminder(1,original,"2035-01-01T10:00:00Z"),"Mirror cleanup failed");
        var latest=ReadShared(await ReadHistory(1)).Items.Single();
        Require(api.ChecklistWrites==writes+1 && latest.NoteHtml==edited.NoteHtml && SameOutstandingReminder(latest,Item(null,"2035-01-01T10:00:00Z")),
            "409 retry lost the concurrent note or the intended reschedule");
        var left=TaskReminderValues(await Api("GET","/tasks/1",null));
        Require(api.TaskWrites==patches+1 && left.Count==1 && RepeatValue(left.Single())==other,"Cleanup kept the old mirror or deleted the new schedule");
    }
    async Task RetryChange(ReminderApi api) {
        foreach(var update in new[]{Item(Weekly.Replace("17:15","17:16")),Item(null,null),Item(Weekly,"2035-01-01T09:00:00.125Z")}) {
            api.Html=OutstandingListHtml(new[]{Item(Weekly)});api.ConcurrentHtml=OutstandingListHtml(new[]{update});
            api.Reminders=new[]{TaskAlarm(Weekly)};
            int writes=api.ChecklistWrites,patches=api.TaskWrites;bool rejected=false;
            try{await SaveOutstandingReminder(1,Item(Weekly),"2035-01-01T10:00:00Z");}
            catch(Exception error){rejected=error.Message.Contains("\u5176\u4ed6\u7a97\u53e3");}
            Require(rejected && writes==api.ChecklistWrites && patches==api.TaskWrites,"409 retry overwrote a new rule, time or removal");
        }
    }
    async Task DismissNote(ReminderApi api) {
        var edited=Item();edited.NoteHtml="<p>teammate</p>";
        api.Html=OutstandingListHtml(new[]{Item()});api.ConcurrentHtml=OutstandingListHtml(new[]{edited});
        api.Reminders=new[]{TaskAlarm(),TaskAlarm(Weekly)};
        int writes=api.ChecklistWrites,patches=api.TaskWrites;
        var popup=new ReminderTarget{TaskId=1,ItemId="i",Due=DateTimeOffset.Parse(At)};
        await DeleteReminderTarget(popup);await DeleteReminderTarget(popup);
        var latest=ReadShared(await ReadHistory(1)).Items.Single();
        var left=TaskReminderValues(await Api("GET","/tasks/1",null));
        Require(api.ChecklistWrites==writes+1 && String.IsNullOrEmpty(latest.ReminderAt) && latest.NoteHtml==edited.NoteHtml &&
            api.TaskWrites==patches+1 && left.Count==1 && RepeatValue(left.Single())==Weekly,
            "Repeated dismissal lost the concurrent note, retained the one-time mirror or deleted the weekly reminder");
    }
    internal async Task CheckReminderSync(ReminderApi api) {
        int failures=0;
        foreach(var check in new Func<ReminderApi,Task>[] {Equivalent,Mirror,StalePopup,RetryNote,RetryChange,DismissNote,Relative,UnknownRule,PreciseTime,DismissRetry,DelayedRefresh}) {
            try{await check(api);Console.WriteLine("PASS "+check.Method.Name);}
            catch(Exception error){failures++;Console.Error.WriteLine("FAIL "+check.Method.Name+": "+error.Message);}
        }
        Require(failures==0,"Reminder failures: "+failures);
    }
}
static class ReminderSyncTests {
    [STAThread]static int Main(){
        Console.OutputEncoding=System.Text.Encoding.UTF8;
        var api=new FloatingWindow.ReminderApi();
        using(var window=new FloatingWindow(api)){
            int code=1;
            // Keep form creation, disposal and retries on the same hidden UI thread.
            var handle=window.Handle;
            window.BeginInvoke(new Action(async delegate {
                try{await window.CheckReminderSync(api);code=0;}
                catch(Exception e){Console.Error.WriteLine(e);}
                finally{Application.ExitThread();}
            }));
            Application.Run();
            if (code == 0) Console.WriteLine("Reminder sync complete");
            return code;
        }
    }
}
'@
$harness = Join-Path $testRoot 'ReminderSyncTests.cs'
[IO.File]::WriteAllText($harness,$source,[Text.UTF8Encoding]::new($true))
$compiler = Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
$binary = Join-Path $testRoot 'ReminderSyncTests.exe'
$sources = @(Get-ChildItem -LiteralPath $PSScriptRoot -Filter 'Floating*.cs' | ForEach-Object FullName)
& $compiler /nologo /target:exe /platform:x64 /optimize+ /main:ReminderSyncTests /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Net.Http.dll /reference:System.Web.Extensions.dll /reference:System.Web.dll ('/out:'+$binary) @sources $harness
if ($LASTEXITCODE -ne 0) { throw 'Reminder sync compilation failed.' }
$stdout = Join-Path $testRoot 'results.txt'
$stderr = Join-Path $testRoot 'errors.txt'
$process = Start-Process -FilePath $binary -WindowStyle Hidden -PassThru -RedirectStandardOutput $stdout -RedirectStandardError $stderr
[void]$process.Handle
if (!$process.WaitForExit(30000)) { $process.Kill(); throw "Reminder sync timeout in $testRoot" }
$process.WaitForExit()
$process.Refresh()
Get-Content -LiteralPath $stdout,$stderr -Encoding UTF8
# Windows PowerShell can omit ExitCode for redirected child processes. Require
# the final marker as well as a clean error stream even when no code is available.
if ($process.ExitCode -or (Get-Item -LiteralPath $stderr).Length -or
    (Get-Content -LiteralPath $stdout -Encoding UTF8 -Tail 1) -ne 'Reminder sync complete') {
    throw "Reminder sync failed in $testRoot (exit $($process.ExitCode))"
}
Write-Output "Results in $testRoot"
