import 'package:material_ui/material_ui.dart';
import 'package:flutter/services.dart';

import 'app_state.dart';
import 'ui/devices_page.dart';
import 'ui/files_page.dart';
import 'ui/me_page.dart';

const accent = Color(0xFF2F6BFF);

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  await app.init();
  SystemChrome.setPreferredOrientations([DeviceOrientation.portraitUp]);
  runApp(const ZhichiApp());
}

class ZhichiApp extends StatelessWidget {
  const ZhichiApp({super.key});

  @override
  Widget build(BuildContext context) {
    ThemeData theme(Brightness b) => ThemeData(
          useMaterial3: true,
          brightness: b,
          colorScheme: ColorScheme.fromSeed(seedColor: accent, brightness: b, dynamicSchemeVariant: DynamicSchemeVariant.fidelity),
          scaffoldBackgroundColor: b == Brightness.light ? const Color(0xFFF4F6FA) : null,
          cardTheme: const CardThemeData(elevation: 0, margin: EdgeInsets.zero),
          appBarTheme: const AppBarTheme(centerTitle: false, scrolledUnderElevation: 0),
        );
    return MaterialApp(
      title: '咫尺远程',
      debugShowCheckedModeBanner: false,
      theme: theme(Brightness.light),
      darkTheme: theme(Brightness.dark),
      home: const HomeShell(),
    );
  }
}

class HomeShell extends StatefulWidget {
  const HomeShell({super.key});
  @override
  State<HomeShell> createState() => _HomeShellState();
}

class _HomeShellState extends State<HomeShell> {
  int _tab = 0;

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: IndexedStack(index: _tab, children: const [DevicesPage(), FilesPage(), MePage()]),
      bottomNavigationBar: NavigationBar(
        selectedIndex: _tab,
        onDestinationSelected: (i) => setState(() => _tab = i),
        destinations: [
          const NavigationDestination(icon: Icon(Icons.desktop_windows_outlined), selectedIcon: Icon(Icons.desktop_windows), label: '设备'),
          NavigationDestination(
            icon: ListenableBuilder(
              listenable: app.files,
              builder: (_, _) => Badge(isLabelVisible: app.files.hasActive, child: const Icon(Icons.folder_outlined)),
            ),
            selectedIcon: const Icon(Icons.folder),
            label: '文件',
          ),
          NavigationDestination(
            icon: Badge(isLabelVisible: (app.signDaysLeft ?? 99) <= 2, child: const Icon(Icons.person_outline)),
            selectedIcon: const Icon(Icons.person),
            label: '我的',
          ),
        ],
      ),
    );
  }
}
