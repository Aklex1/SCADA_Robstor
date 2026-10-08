// Widget settings in %APPDATA%\ROBSTOR\ScadaWidget\settings.json. The token is encrypted for the Windows user (DPAPI);
// the password is never stored.
using System;
using System.Collections.Generic;
using System.IO;
using System.Runtime.Serialization;
using System.Security.Cryptography;
using System.Text;
using Microsoft.Win32;

namespace ScadaWidget
{
    // one card of the widget: a section, or one zone of it (Zone = "")
    [DataContract] public class Pick
    {
        [DataMember(Name = "segment")] public string Segment;
        [DataMember(Name = "zone")] public string Zone = "";
        [DataMember(Name = "title")] public string Title;
        // switch the whole card off when the PC goes to sleep (or shuts down / logs off)
        [DataMember(Name = "off_on_sleep")] public bool OffOnSleep;
        public string Key => Segment + "|" + Zone;
    }

    [DataContract] public class WidgetSettings
    {
        [DataMember(Name = "server")] public string Server = "https://scada.tsst.su";
        [DataMember(Name = "user")] public string User = "";
        [DataMember(Name = "token_dpapi")] public string TokenProtected = "";
        [DataMember(Name = "location")] public string Location = "";
        [DataMember(Name = "picks")] public List<Pick> Picks = new List<Pick>();
        [DataMember(Name = "left")] public double Left = double.NaN;
        [DataMember(Name = "top")] public double Top = double.NaN;
        [DataMember(Name = "topmost")] public bool Topmost;
        [DataMember(Name = "show_devices")] public bool ShowDevices = true;
        [DataMember(Name = "instance")] public string Instance;      // this widget for SCADA's «на связи» lease
        [DataMember(Name = "lease_min")] public int LeaseMin = 3;   // silent so long → SCADA switches «выкл. при сне» cards off

        public string InstanceId
        {
            get
            {
                if (string.IsNullOrEmpty(Instance)) Instance = Guid.NewGuid().ToString("N");
                return Instance;
            }
        }

        static string Dir => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "ROBSTOR", "ScadaWidget");
        static string File_ => Path.Combine(Dir, "settings.json");

        public string Token
        {
            get
            {
                if (string.IsNullOrEmpty(TokenProtected)) return null;
                try { return Encoding.UTF8.GetString(ProtectedData.Unprotect(Convert.FromBase64String(TokenProtected), null, DataProtectionScope.CurrentUser)); }
                catch { return null; }
            }
            set
            {
                TokenProtected = string.IsNullOrEmpty(value) ? "" :
                    Convert.ToBase64String(ProtectedData.Protect(Encoding.UTF8.GetBytes(value), null, DataProtectionScope.CurrentUser));
            }
        }

        public static WidgetSettings Load()
        {
            try
            {
                if (File.Exists(File_)) return Api.Parse<WidgetSettings>(File.ReadAllText(File_, Encoding.UTF8)) ?? new WidgetSettings();
            }
            catch { }
            return new WidgetSettings();
        }

        public void Save()
        {
            Directory.CreateDirectory(Dir);
            File.WriteAllText(File_, Api.Json(this), Encoding.UTF8);
        }

        // autostart with Windows: HKCU\...\Run (no admin rights needed)
        const string RunKey = @"Software\Microsoft\Windows\CurrentVersion\Run";
        const string RunName = "ROBSTOR SCADA Widget";

        public static bool Autostart
        {
            get
            {
                using (var k = Registry.CurrentUser.OpenSubKey(RunKey)) return k?.GetValue(RunName) != null;
            }
            set
            {
                using (var k = Registry.CurrentUser.CreateSubKey(RunKey))
                {
                    if (value) k.SetValue(RunName, "\"" + System.Reflection.Assembly.GetExecutingAssembly().Location + "\"");
                    else k.DeleteValue(RunName, false);
                }
            }
        }
    }
}
