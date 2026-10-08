// SCADA API used by the widget: login (widget token), tree of locations → sections → zones → devices, switch.
using System;
using System.Collections.Generic;
using System.IO;
using System.Net;
using System.Net.Http;
using System.Runtime.Serialization;
using System.Runtime.Serialization.Json;
using System.Text;
using System.Threading.Tasks;

namespace ScadaWidget
{
    [DataContract] public class WNode
    {
        [DataMember(Name = "id")] public string Id;
        [DataMember(Name = "name")] public string Name;
        [DataMember(Name = "kind")] public string Kind;
        [DataMember(Name = "zone")] public string Zone;
        [DataMember(Name = "on")] public bool On;
        [DataMember(Name = "value")] public string Value;
        [DataMember(Name = "available")] public bool Available;
        [DataMember(Name = "auto")] public bool Auto;
        [DataMember(Name = "can_switch")] public bool CanSwitch;
    }

    [DataContract] public class WSegment
    {
        [DataMember(Name = "id")] public string Id;
        [DataMember(Name = "name")] public string Name;
        [DataMember(Name = "unlocked")] public bool Unlocked;
        [DataMember(Name = "zones")] public List<string> Zones = new List<string>();
        [DataMember(Name = "nodes")] public List<WNode> Nodes = new List<WNode>();
    }

    [DataContract] public class WLocation
    {
        [DataMember(Name = "id")] public string Id;
        [DataMember(Name = "name")] public string Name;
        [DataMember(Name = "floor")] public string Floor;
        [DataMember(Name = "segments")] public List<WSegment> Segments = new List<WSegment>();
    }

    [DataContract] class LoginReq
    {
        [DataMember(Name = "username")] public string Username;
        [DataMember(Name = "password")] public string Password;
        [DataMember(Name = "widget")] public bool Widget = true;
    }

    [DataContract] class LoginResp
    {
        [DataMember(Name = "token")] public string Token;
        [DataMember(Name = "error")] public string Error;
    }

    [DataContract] class ErrResp { [DataMember(Name = "error")] public string Error; }

    [DataContract] class SwitchReq
    {
        [DataMember(Name = "segment")] public string Segment;
        [DataMember(Name = "zone")] public string Zone;
        [DataMember(Name = "on")] public bool On;
    }

    [DataContract] public class SwitchSkip
    {
        [DataMember(Name = "name")] public string Name;
        [DataMember(Name = "reason")] public string Reason;
    }

    [DataContract] public class SwitchResp
    {
        [DataMember(Name = "done")] public int Done;
        [DataMember(Name = "skipped")] public List<SwitchSkip> Skipped = new List<SwitchSkip>();
    }

    [DataContract] class CommandReq { [DataMember(Name = "action")] public string Action; }

    [DataContract] class LeasePick
    {
        [DataMember(Name = "segment")] public string Segment;
        [DataMember(Name = "zone")] public string Zone;
        [DataMember(Name = "title")] public string Title;
    }

    [DataContract] class HeartbeatReq
    {
        [DataMember(Name = "id")] public string Id;
        [DataMember(Name = "pc")] public string Pc;
        [DataMember(Name = "ttl_min")] public int TtlMin;
        [DataMember(Name = "bye")] public bool Bye;
        [DataMember(Name = "picks")] public List<LeasePick> Picks = new List<LeasePick>();
    }

    public class ApiException : Exception
    {
        public int Status;
        public ApiException(int status, string msg) : base(msg) { Status = status; }
    }

    public static class Api
    {
        static readonly HttpClient http;

        static Api()
        {
            ServicePointManager.SecurityProtocol = SecurityProtocolType.Tls12 | (SecurityProtocolType)12288; // TLS 1.2 / 1.3
            http = new HttpClient { Timeout = TimeSpan.FromSeconds(12) };
        }

        public static string Json<T>(T v)
        {
            using (var ms = new MemoryStream())
            {
                new DataContractJsonSerializer(typeof(T)).WriteObject(ms, v);
                return Encoding.UTF8.GetString(ms.ToArray());
            }
        }

        public static T Parse<T>(string s)
        {
            using (var ms = new MemoryStream(Encoding.UTF8.GetBytes(s)))
                return (T)new DataContractJsonSerializer(typeof(T)).ReadObject(ms);
        }

        static async Task<string> Send(HttpMethod method, string server, string path, string token, string body)
        {
            var req = new HttpRequestMessage(method, server.TrimEnd('/') + path);
            if (token != null) req.Headers.Authorization = new System.Net.Http.Headers.AuthenticationHeaderValue("Bearer", token);
            if (body != null) req.Content = new StringContent(body, Encoding.UTF8, "application/json");
            HttpResponseMessage resp;
            try { resp = await http.SendAsync(req).ConfigureAwait(false); }
            catch (Exception e) { throw new ApiException(0, "нет связи с SCADA: " + (e.InnerException?.Message ?? e.Message)); }
            var text = await resp.Content.ReadAsStringAsync().ConfigureAwait(false);
            if (!resp.IsSuccessStatusCode)
            {
                string msg = text;
                try { msg = Parse<ErrResp>(text).Error ?? text; } catch { }
                throw new ApiException((int)resp.StatusCode, string.IsNullOrWhiteSpace(msg) ? "ошибка " + (int)resp.StatusCode : msg.Trim());
            }
            return text;
        }

        public static async Task<string> Login(string server, string user, string password)
        {
            var r = Parse<LoginResp>(await Send(HttpMethod.Post, server, "/api/login", null,
                Json(new LoginReq { Username = user, Password = password })));
            if (string.IsNullOrEmpty(r.Token)) throw new ApiException(401, r.Error ?? "вход не выполнен");
            return r.Token;
        }

        public static async Task<List<WLocation>> Tree(string server, string token) =>
            Parse<List<WLocation>>(await Send(HttpMethod.Get, server, "/api/widget/tree", token, null));

        public static async Task<SwitchResp> Switch(string server, string token, string segment, string zone, bool on) =>
            Parse<SwitchResp>(await Send(HttpMethod.Post, server, "/api/widget/switch", token,
                Json(new SwitchReq { Segment = segment, Zone = zone ?? "", On = on })));

        // «на связи»: cards with «выкл. при сне»; SCADA switches them off itself if the reports stop for ttl minutes
        public static async Task Heartbeat(string server, string token, WidgetSettings cfg, bool bye)
        {
            var req = new HeartbeatReq { Id = cfg.InstanceId, Pc = Environment.MachineName, TtlMin = cfg.LeaseMin, Bye = bye };
            if (!bye)
                foreach (var p in cfg.Picks)
                    if (p.OffOnSleep) req.Picks.Add(new LeasePick { Segment = p.Segment, Zone = p.Zone ?? "", Title = p.Title });
            await Send(HttpMethod.Post, server, "/api/widget/heartbeat", token, Json(req)).ConfigureAwait(false);
        }

        public static async Task Command(string server, string token, string node, string action) =>
            await Send(HttpMethod.Post, server, "/api/nodes/" + Uri.EscapeDataString(node) + "/command", token,
                Json(new CommandReq { Action = action }));
    }
}
