// Entry point: one instance per Windows user, tray icon (show / settings / exit).
// --demo: sample data without SCADA; --shot <dir>: render the widget and its settings to PNG (with --demo) and exit.
using System;
using System.IO;
using System.Linq;
using System.Threading;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using WinForms = System.Windows.Forms;

namespace ScadaWidget
{
    public static class Program
    {
        [STAThread]
        public static void Main(string[] args)
        {
            bool demo = args.Contains("--demo");
            int si = Array.IndexOf(args, "--shot");
            string shotDir = si >= 0 && si + 1 < args.Length ? args[si + 1] : null;

            using (var mutex = new Mutex(true, @"Local\ROBSTOR.ScadaWidget" + (demo ? ".demo" : ""), out bool first))
            {
                if (!first && shotDir == null) return; // already running: its tray icon is there
                var app = new Application { ShutdownMode = ShutdownMode.OnExplicitShutdown };
                var cfg = demo ? Demo.Settings() : WidgetSettings.Load();
                var main = new MainWindow(cfg, demo);

                if (shotDir != null)
                {
                    app.Startup += async (s, e) => { await Shots(main, cfg, demo, shotDir); app.Shutdown(); };
                    app.Run();
                    return;
                }

                var tray = new WinForms.NotifyIcon
                {
                    Text = "ROBSTOR SCADA — виджет",
                    Icon = System.Drawing.Icon.ExtractAssociatedIcon(System.Reflection.Assembly.GetExecutingAssembly().Location),
                    Visible = true,
                };
                void Settings()
                {
                    var w = new SettingsWindow(cfg, demo);
                    w.Saved += () => { main.ApplySettings(); Beat(false); };
                    w.ShowDialog();
                }
                main.OpenSettings += Settings;
                var menu = new WinForms.ContextMenuStrip();
                menu.Items.Add("Показать виджет", null, (s, e) => { main.Show(); main.Activate(); });
                menu.Items.Add("Настройки…", null, (s, e) => Settings());
                menu.Items.Add("-");
                menu.Items.Add("Выход", null, (s, e) =>
                {
                    try { cfg.Save(); } catch { }
                    var tok = cfg.Token; // closed on purpose: SCADA must not switch anything off
                    if (!demo && tok != null) try { Task.Run(() => Api.Heartbeat(cfg.Server, tok, cfg, true)).Wait(3000); } catch { }
                    tray.Visible = false;
                    app.Shutdown();
                });
                tray.ContextMenuStrip = menu;
                tray.DoubleClick += (s, e) => { main.Show(); main.Activate(); };

                // «на связи» for SCADA every minute: if this PC goes silent (sleep without network, freeze, cable),
                // SCADA switches the «выкл. при сне» cards off by itself after LeaseMin minutes
                void Beat(bool bye)
                {
                    var tok = cfg.Token;
                    if (demo || tok == null) return;
                    _ = Task.Run(async () => { try { await Api.Heartbeat(cfg.Server, tok, cfg, bye).ConfigureAwait(false); } catch { } });
                }
                var beat = new System.Windows.Threading.DispatcherTimer { Interval = TimeSpan.FromSeconds(60) };
                beat.Tick += (s, e) => Beat(false);

                // PC goes to sleep / shuts down / logs off: switch the marked cards off (Windows waits a few seconds for us)
                void OffOnSleep()
                {
                    var tok = cfg.Token;
                    if (demo || tok == null) return;
                    var list = cfg.Picks.Where(p => p.OffOnSleep).ToList();
                    if (list.Count == 0) return;
                    var t = Task.Run(async () =>
                    {
                        foreach (var p in list)
                            try { await Api.Switch(cfg.Server, tok, p.Segment, p.Zone, false).ConfigureAwait(false); } catch { }
                        try { await Api.Heartbeat(cfg.Server, tok, cfg, true).ConfigureAwait(false); } catch { } // done — no lease to expire
                    });
                    t.Wait(TimeSpan.FromSeconds(4));
                }
                Microsoft.Win32.SystemEvents.PowerModeChanged += (s, e) =>
                {
                    if (e.Mode == Microsoft.Win32.PowerModes.Suspend) OffOnSleep();
                    else if (e.Mode == Microsoft.Win32.PowerModes.Resume) app.Dispatcher.BeginInvoke(new Action(() => Beat(false)));
                };
                Microsoft.Win32.SystemEvents.SessionEnding += (s, e) => OffOnSleep();

                app.Startup += (s, e) =>
                {
                    main.Show();
                    Beat(false);
                    beat.Start();
                    if (!demo && cfg.Token == null) Settings(); // first start: sign in and choose sections
                };
                app.Run();
                tray.Visible = false;
                tray.Dispose();
            }
        }

        static async Task Shots(MainWindow main, WidgetSettings cfg, bool demo, string dir)
        {
            Directory.CreateDirectory(dir);
            main.Left = 40;
            main.Top = 40;
            main.Show();
            await main.Refresh();
            await Task.Delay(400);
            Save(main, Path.Combine(dir, "widget.png"));

            var set = new SettingsWindow(cfg, demo) { WindowStartupLocation = WindowStartupLocation.Manual, Left = 400, Top = 20 };
            set.Show();
            await Task.Delay(600);
            Save(set, Path.Combine(dir, "settings.png"));
            set.Close();

            cfg.ShowDevices = false; // compact variant: only the section buttons
            await main.Refresh();
            await Task.Delay(300);
            Save(main, Path.Combine(dir, "widget-compact.png"));
            main.Close();
        }

        static void Save(Window w, string file)
        {
            w.UpdateLayout();
            var el = (FrameworkElement)w.Content;
            var dpi = VisualTreeHelper.GetDpi(w);
            int pw = (int)Math.Ceiling(el.ActualWidth * dpi.DpiScaleX * 1.5), ph = (int)Math.Ceiling(el.ActualHeight * dpi.DpiScaleY * 1.5);
            var rtb = new RenderTargetBitmap(pw, ph, 96 * dpi.DpiScaleX * 1.5, 96 * dpi.DpiScaleY * 1.5, PixelFormats.Pbgra32);
            // settings window has an opaque background; the widget is transparent around the rounded card
            var dv = new DrawingVisual();
            using (var dc = dv.RenderOpen())
            {
                dc.DrawRectangle(w.Background is SolidColorBrush b && b.Color.A > 0 ? b : new SolidColorBrush(Color.FromRgb(0x1d, 0x2b, 0x3a)), null, new Rect(0, 0, el.ActualWidth, el.ActualHeight));
                dc.DrawRectangle(new VisualBrush(el), null, new Rect(0, 0, el.ActualWidth, el.ActualHeight));
            }
            rtb.Render(dv);
            var enc = new PngBitmapEncoder();
            enc.Frames.Add(BitmapFrame.Create(rtb));
            using (var f = File.Create(file)) enc.Save(f);
        }
    }

    // sample data for --demo (looks like the restaurant: «Музыка» + «Освещение» with zones)
    static class Demo
    {
        public static WidgetSettings Settings() => new WidgetSettings
        {
            Location = "restoran",
            Picks = { new Pick { Segment = "restoran.music", Title = "Музыка", OffOnSleep = true }, new Pick { Segment = "restoran.light", Zone = "Зал", Title = "Освещение · Зал" } },
        };

        static WNode N(string id, string name, string kind, bool on, string zone = "", bool avail = true, bool auto = false) =>
            new WNode { Id = id, Name = name, Kind = kind, On = on, Value = on ? "on" : "off", Zone = zone, Available = avail, Auto = auto, CanSwitch = true };

        public static System.Collections.Generic.List<WLocation> Tree() => new System.Collections.Generic.List<WLocation>
        {
            new WLocation
            {
                Id = "restoran", Name = "Ресторан", Floor = "16 этаж",
                Segments =
                {
                    new WSegment { Id = "restoran.music", Name = "Музыка", Unlocked = true, Nodes = { N("m1", "Колонки ведущие", "relay", true), N("m2", "Колонки ведомые", "relay", false) } },
                    new WSegment { Id = "restoran.light", Name = "Освещение", Unlocked = true, Zones = { "Бар", "Зал" },
                        Nodes = { N("l1", "Декор", "light", true, "Зал"), N("l2", "Трубы", "light", false, "Зал"), N("l3", "Цилиндры", "light", false, "Зал"), N("l4", "Переговорная", "light", false, "Бар") } },
                    new WSegment { Id = "restoran.curtains", Name = "Шторы и портьеры", Unlocked = true, Nodes = { N("c1", "Портьера переговорная", "cover", false) } },
                    new WSegment { Id = "restoran.heating", Name = "Отопление", Unlocked = true, Zones = { "Scene", "Theater" },
                        Nodes = { N("h1", "Тепловентилятор ID18", "fan", false, "Scene", auto: true), N("h2", "Тепловентилятор ID16", "fan", false, "Theater", auto: true) } },
                },
            },
        };
    }
}
