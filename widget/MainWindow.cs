// The widget: cards of the chosen sections / zones with «Вкл всё / Выкл всё» and the devices (click = switch).
using System;
using System.Collections.Generic;
using System.Linq;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Threading;

namespace ScadaWidget
{
    public class MainWindow : Window
    {
        readonly WidgetSettings cfg;
        readonly bool demo;
        readonly StackPanel cards = new StackPanel();
        readonly TextBlock status = Ui.T("", 11, Ui.Faint);
        readonly TextBlock locTitle = Ui.T("", 12, Ui.Muted);
        readonly DispatcherTimer timer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(5) };
        List<WLocation> tree = new List<WLocation>();
        bool busy;
        public event Action OpenSettings;

        public MainWindow(WidgetSettings cfg, bool demo)
        {
            this.cfg = cfg;
            this.demo = demo;
            Title = "ROBSTOR SCADA — виджет";
            WindowStyle = WindowStyle.None;
            AllowsTransparency = true;
            Background = Brushes.Transparent;
            ResizeMode = ResizeMode.NoResize;
            ShowInTaskbar = false;
            Width = 300;
            SizeToContent = SizeToContent.Height;
            Topmost = cfg.Topmost;
            FontFamily = new FontFamily("Segoe UI");
            if (!double.IsNaN(cfg.Left)) { WindowStartupLocation = WindowStartupLocation.Manual; Left = cfg.Left; Top = cfg.Top; }
            else
            {
                WindowStartupLocation = WindowStartupLocation.Manual;
                Left = SystemParameters.WorkArea.Right - Width - 24;
                Top = SystemParameters.WorkArea.Top + 24;
            }

            // header: logo text, location, settings, hide
            var head = new DockPanel { Margin = new Thickness(0, 0, 0, 8), Background = Brushes.Transparent, Cursor = Cursors.SizeAll };
            var gear = Ui.Btn("⚙", Ui.Muted, Brushes.Transparent, 14);
            gear.Padding = new Thickness(6, 0, 6, 1);
            gear.ToolTip = "Настройки виджета";
            gear.Click += (s, e) => OpenSettings?.Invoke();
            var hide = Ui.Btn("—", Ui.Muted, Brushes.Transparent, 12);
            hide.Padding = new Thickness(7, 0, 7, 2);
            hide.ToolTip = "Свернуть в трей (значок у часов)";
            hide.Click += (s, e) => Hide();
            DockPanel.SetDock(hide, Dock.Right);
            DockPanel.SetDock(gear, Dock.Right);
            head.Children.Add(hide);
            head.Children.Add(gear);
            var titles = new StackPanel();
            var brand = new StackPanel { Orientation = Orientation.Horizontal };
            brand.Children.Add(new System.Windows.Shapes.Ellipse { Width = 8, Height = 8, Fill = Ui.Blue, Margin = new Thickness(0, 0, 6, 0), VerticalAlignment = VerticalAlignment.Center });
            brand.Children.Add(Ui.T("ROBSTOR SCADA", 13, Ui.Text, FontWeights.SemiBold));
            titles.Children.Add(brand);
            titles.Children.Add(locTitle);
            head.Children.Add(titles);
            head.MouseLeftButtonDown += (s, e) => { if (e.ButtonState == MouseButtonState.Pressed) DragMove(); };

            var root = new StackPanel();
            root.Children.Add(head);
            root.Children.Add(cards);
            root.Children.Add(status);
            Content = new Border
            {
                Background = Ui.Bg, BorderBrush = Ui.Border, BorderThickness = new Thickness(1), CornerRadius = new CornerRadius(16),
                Padding = new Thickness(12), Child = root,
                Effect = new System.Windows.Media.Effects.DropShadowEffect { BlurRadius = 18, ShadowDepth = 0, Opacity = 0.45 }
            };
            Margin = new Thickness(0);

            LocationChanged += (s, e) => { cfg.Left = Left; cfg.Top = Top; };
            Deactivated += (s, e) => { try { cfg.Save(); } catch { } };
            timer.Tick += async (s, e) => await Refresh();
            Loaded += async (s, e) => { await Refresh(); timer.Start(); };
        }

        public async Task Refresh()
        {
            if (busy) return;
            busy = true;
            try
            {
                if (demo) tree = Demo.Tree();
                else
                {
                    var tok = cfg.Token;
                    if (tok == null) { Render("Виджет не подключён — нажмите ⚙ и войдите в SCADA."); return; }
                    tree = await Api.Tree(cfg.Server, tok);
                }
                Render(null);
                status.Text = "обновлено " + DateTime.Now.ToString("HH:mm:ss");
                status.Foreground = Ui.Faint;
            }
            catch (ApiException e)
            {
                if (e.Status == 401) { cfg.Token = null; try { cfg.Save(); } catch { } Render("Сессия виджета завершена (сменён пароль?) — войдите снова в ⚙."); }
                else { status.Text = e.Message; status.Foreground = Ui.Red; }
            }
            finally { busy = false; }
        }

        public void ApplySettings()
        {
            Topmost = cfg.Topmost;
            _ = Refresh();
        }

        void Render(string message)
        {
            cards.Children.Clear();
            var loc = tree.FirstOrDefault(l => l.Id == cfg.Location);
            locTitle.Text = loc != null ? loc.Floor + " · " + loc.Name : "";
            if (message != null) { cards.Children.Add(Ui.Card(new TextBlock { Text = message, Foreground = Ui.Muted, TextWrapping = TextWrapping.Wrap, FontSize = 12 })); return; }
            if (cfg.Picks.Count == 0) { cards.Children.Add(Ui.Card(new TextBlock { Text = "Разделы не выбраны — нажмите ⚙.", Foreground = Ui.Muted, FontSize = 12 })); return; }
            foreach (var p in cfg.Picks)
            {
                var seg = tree.SelectMany(l => l.Segments).FirstOrDefault(s => s.Id == p.Segment);
                if (seg == null) { cards.Children.Add(Ui.Card(Ui.T(p.Title + " — нет доступа или раздел удалён", 12, Ui.Muted))); continue; }
                cards.Children.Add(CardFor(seg, p.Zone));
            }
        }

        UIElement CardFor(WSegment seg, string zone)
        {
            var nodes = seg.Nodes.Where(n => string.IsNullOrEmpty(zone) || n.Zone == zone).ToList();
            int on = nodes.Count(n => n.On && n.Available);
            var box = new StackPanel();

            var head = new DockPanel();
            var count = Ui.T(on == 0 ? "выкл" : on == nodes.Count ? "всё вкл" : "вкл " + on + " из " + nodes.Count, 11, on > 0 ? Ui.Green : Ui.Muted);
            count.VerticalAlignment = VerticalAlignment.Center;
            DockPanel.SetDock(count, Dock.Right);
            head.Children.Add(count);
            var title = new StackPanel { Orientation = Orientation.Horizontal };
            title.Children.Add(Ui.T(string.IsNullOrEmpty(zone) ? seg.Name : seg.Name + " · " + zone, 14, Ui.Text, FontWeights.SemiBold));
            if (cfg.Picks.Any(p => p.Segment == seg.Id && (p.Zone ?? "") == (zone ?? "") && p.OffOnSleep))
                title.Children.Add(new TextBlock { Text = "☾", Foreground = Ui.Muted, FontSize = 13, Margin = new Thickness(6, 0, 0, 0), VerticalAlignment = VerticalAlignment.Center,
                    ToolTip = "Выключается, когда ПК уходит в сон или выключается" });
            head.Children.Add(title);
            box.Children.Add(head);

            bool canAny = nodes.Any(n => n.CanSwitch && !n.Auto);
            string why = !seg.Unlocked ? "раздел «только наблюдение» — управление разрешает администратор"
                : !nodes.Any(n => n.CanSwitch) ? "нет прав на управление"
                : nodes.All(n => n.Auto) ? "все приборы в «Авто» — управляет сценарий" : null;

            var btns = new UniformGrid2(2) { Margin = new Thickness(0, 8, 0, 0) };
            bool cover = nodes.Any(n => n.Kind == "cover");
            var bOn = Ui.Btn(cover ? "▲ Открыть всё" : "Включить всё", Ui.Green, Ui.GreenBg, 13);
            var bOff = Ui.Btn(cover ? "▼ Закрыть всё" : "Выключить всё", Ui.Text, Ui.Tile, 13);
            bOn.Margin = new Thickness(0, 0, 4, 0);
            bOff.Margin = new Thickness(4, 0, 0, 0);
            bOn.Padding = bOff.Padding = new Thickness(6, 7, 6, 7);
            bOn.IsEnabled = bOff.IsEnabled = canAny;
            bOn.Click += async (s, e) => await SwitchAll(seg, zone, true);
            bOff.Click += async (s, e) => await SwitchAll(seg, zone, false);
            btns.Add(bOn);
            btns.Add(bOff);
            box.Children.Add(btns);
            if (why != null) box.Children.Add(new TextBlock { Text = why, Foreground = Ui.Yellow, FontSize = 11, TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0, 6, 0, 0) });

            if (cfg.ShowDevices)
            {
                var list = new StackPanel { Margin = new Thickness(0, 8, 0, 0) };
                foreach (var n in nodes) list.Children.Add(Row(n));
                box.Children.Add(list);
            }
            return Ui.Card(box);
        }

        UIElement Row(WNode n)
        {
            var row = new DockPanel { Margin = new Thickness(0, 2, 0, 2), Background = Brushes.Transparent };
            var st = Ui.T(!n.Available ? "нет связи" : StateRu(n), 11, !n.Available ? Ui.Red : n.On ? Ui.Green : Ui.Muted);
            st.VerticalAlignment = VerticalAlignment.Center;
            DockPanel.SetDock(st, Dock.Right);
            row.Children.Add(st);
            var dot = Ui.Dot(n.On, n.Available);
            dot.Margin = new Thickness(0, 0, 8, 0);
            DockPanel.SetDock(dot, Dock.Left);
            row.Children.Add(dot);
            var name = Ui.T(n.Name + (n.Auto ? "  · А" : ""), 12.5, Ui.Text);
            name.VerticalAlignment = VerticalAlignment.Center;
            row.Children.Add(name);
            bool can = n.CanSwitch && !n.Auto && n.Available;
            if (can)
            {
                row.Cursor = Cursors.Hand;
                row.ToolTip = n.On ? "Нажмите, чтобы выключить" : "Нажмите, чтобы включить";
                row.MouseLeftButtonUp += async (s, e) =>
                {
                    var action = n.Kind == "cover" ? (n.On ? "close" : "open") : (n.On ? "off" : "on");
                    await Run(async () => { if (!demo) await Api.Command(cfg.Server, cfg.Token, n.Id, action); }, n.Name + ": " + (n.On ? "выключено" : "включено"));
                };
            }
            else row.ToolTip = n.Auto ? "В режиме «Авто» — управляет сценарий" : !n.Available ? "Нет связи с прибором" : "Нет прав или раздел заблокирован";
            return new Border { Child = row, Padding = new Thickness(6, 4, 6, 4), CornerRadius = new CornerRadius(8), Background = Ui.Panel2, Margin = new Thickness(0, 2, 0, 2) };
        }

        static string StateRu(WNode n)
        {
            if (n.Kind == "cover") return n.On ? "открыто" : "закрыто";
            if (n.Kind == "climate") return n.On ? n.Value : "выкл";
            return n.On ? "ВКЛ" : "выкл";
        }

        async Task SwitchAll(WSegment seg, string zone, bool on)
        {
            await Run(async () =>
            {
                if (demo) return;
                var r = await Api.Switch(cfg.Server, cfg.Token, seg.Id, zone, on);
                if (r.Skipped.Count > 0)
                    throw new ApiException(200, (r.Done > 0 ? "сделано " + r.Done + "; " : "") + "не переключены: " +
                        string.Join("; ", r.Skipped.Select(x => x.Name + " — " + x.Reason)));
            }, (string.IsNullOrEmpty(zone) ? seg.Name : zone) + ": " + (on ? "включено" : "выключено"));
        }

        async Task Run(Func<Task> f, string ok)
        {
            try
            {
                await f();
                status.Text = ok;
                status.Foreground = Ui.Green;
                await Task.Delay(700);
                await Refresh();
                status.Text = ok;
                status.Foreground = Ui.Green;
            }
            catch (ApiException e) { status.Text = e.Message; status.Foreground = e.Status == 200 ? Ui.Yellow : Ui.Red; }
        }
    }

    // two equal columns
    class UniformGrid2 : System.Windows.Controls.Primitives.UniformGrid
    {
        public UniformGrid2(int cols) { Columns = cols; }
        public void Add(UIElement e) => Children.Add(e);
    }
}
