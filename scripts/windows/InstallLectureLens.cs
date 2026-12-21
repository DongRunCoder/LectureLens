using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Windows.Forms;

internal static class InstallLectureLens
{
    private const string AppName = "LectureLens";
    private const string InstallerTitle = AppName + " Setup";
    private const string Executable = AppName + ".exe";
    private const string MarkerFile = ".lecturelens-install";
    private const string LegacyMarker = "LectureLens Windows installation";
    private const string PreviousMarker = "LectureLens Windows installation v2";
    private const string MarkerContents = "LectureLens Windows installation v3";
    private const string ReleaseFile = ".lecturelens-release";
    private const string ReleaseHeader = "LectureLens Windows release 1";
    private const string JournalHeader = "LectureLens setup 2";
    private const string PreviousJournalHeader = "LectureLens setup 1";
    private static readonly Regex RecordingDraft = new Regex(
        @"^[a-z0-9_-]{1,128}~[0-9]+\.draft(?:-[a-f0-9-]+\.tmp)?\z",
        RegexOptions.IgnoreCase | RegexOptions.CultureInvariant);
    private const string SetupUsage = "Usage: Install LectureLens.exe --silent --destination <absolute-path> " +
        "[--data-dir <absolute-path>] [--rollback]";

    [DllImport("kernel32.dll")]
    private static extern bool AttachConsole(uint processId);

    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    private static extern bool MoveFileEx(string existing, string destination, int flags);

    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    private static extern uint GetLongPathName(string path, StringBuilder expanded, uint size);

    private const int ReplaceExisting = 1;
    private const int WriteThrough = 8;

    [STAThread]
    private static int Main(string[] args)
    {
        // Bundled Python packages can exceed MAX_PATH after the release is extracted.
        AppContext.SetSwitch("Switch.System.IO.UseLegacyPathHandling", false);
        AppContext.SetSwitch("Switch.System.IO.BlockLongPaths", false);

        bool interactive = args.Length == 0;
        if (!interactive)
            AttachConsole(uint.MaxValue);

        try
        {
            string package = ExpandPathAliases(Path.GetFullPath(AppDomain.CurrentDomain.BaseDirectory));
            string source = Path.Combine(package, "app");
            var options = ParseOptions(args);
            if (IsSameOrBelow(options.Destination, package) || IsSameOrBelow(package, options.Destination))
                throw new IOException("Choose an installation folder outside the extracted release.");

            if (interactive && MessageBox.Show("Install LectureLens for your Windows account?\n\n" + options.Destination,
                InstallerTitle, MessageBoxButtons.OKCancel, MessageBoxIcon.Question) != DialogResult.OK)
                return 0;

            string cleanupNotice;
            using (var mutex = new Mutex(false, @"Local\LectureLensSetup-" + InstallIdentity(options.Destination)))
            {
                bool locked;
                try { locked = mutex.WaitOne(0); }
                catch (AbandonedMutexException) { locked = true; }
                if (!locked)
                    throw new IOException("Another setup is running for this installation folder.");
                try { cleanupNotice = Install(source, options); }
                finally { mutex.ReleaseMutex(); }
            }

            if (interactive)
                OfferLaunch(options.Destination, cleanupNotice);
            else if (cleanupNotice != null)
                Console.Error.WriteLine(cleanupNotice);
            return 0;
        }
        catch (Exception error)
        {
            if (interactive)
                MessageBox.Show(error.Message, InstallerTitle, MessageBoxButtons.OK, MessageBoxIcon.Error);
            else
                Console.Error.WriteLine(error.Message);
            return 1;
        }
    }

    private sealed class Options
    {
        public string Destination;
        public string DataDir;
        public bool Rollback;
    }

    private static Options ParseOptions(string[] args)
    {
        var options = new Options();
        if (args.Length == 0)
        {
            options.Destination = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
                "Programs", AppName);
        }
        else
        {
            if (args.Length < 3 || args[0] != "--silent" || args[1] != "--destination")
                throw new ArgumentException(SetupUsage);
            options.Destination = args[2];
            for (int index = 3; index < args.Length; index++)
            {
                if (args[index] == "--rollback" && !options.Rollback)
                    options.Rollback = true;
                else if (args[index] == "--data-dir" && options.DataDir == null && index + 1 < args.Length)
                    options.DataDir = args[++index];
                else
                    throw new ArgumentException(SetupUsage);
            }
        }
        if (options.DataDir == null)
        {
            string appData = Environment.GetEnvironmentVariable("APPDATA");
            if (string.IsNullOrEmpty(appData))
                appData = Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData);
            options.DataDir = Path.Combine(appData, AppName, "data");
        }
        options.Destination = NormalizeDestination(options.Destination);
        options.DataDir = NormalizeDestination(options.DataDir);
        return options;
    }

    private static string NormalizeDestination(string path)
    {
        string root = Path.GetPathRoot(path);
        if (root == null || root.Length < 3 || path.StartsWith(@"\\?\") || path.StartsWith(@"\\.\"))
            throw new ArgumentException("Use a full installation path such as C:\\Apps\\LectureLens.");
        string fullPath = Path.GetFullPath(path).TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar);
        if (string.Equals(fullPath, root.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar),
            StringComparison.OrdinalIgnoreCase))
            throw new ArgumentException("Choose a folder below the root of the drive.");
        return ExpandPathAliases(fullPath);
    }

    private static string ExpandPathAliases(string path)
    {
        var missing = new Stack<string>();
        string existing = path;
        while (!Directory.Exists(existing))
        {
            string parent = Path.GetDirectoryName(existing);
            if (string.IsNullOrEmpty(parent))
                return path;
            missing.Push(Path.GetFileName(existing));
            existing = parent;
        }

        // Expand an existing ancestor so a short alias cannot give the same
        // installation a second mutex or disguise a nested workspace path.
        var expanded = new StringBuilder(32768);
        uint count = GetLongPathName(ExtendedPath(existing), expanded, (uint)expanded.Capacity);
        if (count == 0 || count >= expanded.Capacity)
            throw new IOException("Setup could not resolve this Windows folder: " + existing);
        string resolved = expanded.ToString();
        if (resolved.StartsWith(@"\\?\UNC\", StringComparison.OrdinalIgnoreCase))
            resolved = @"\\" + resolved.Substring(8);
        else if (resolved.StartsWith(@"\\?\", StringComparison.Ordinal))
            resolved = resolved.Substring(4);
        foreach (string component in missing)
            resolved = Path.Combine(resolved, component);
        return resolved;
    }

    private static bool IsSameOrBelow(string path, string root)
    {
        root = root.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar);
        return string.Equals(path, root, StringComparison.OrdinalIgnoreCase) ||
            path.StartsWith(root + Path.DirectorySeparatorChar, StringComparison.OrdinalIgnoreCase);
    }

    private static string InstallIdentity(string destination)
    {
        using (var digest = SHA256.Create())
        {
            byte[] hash = digest.ComputeHash(Encoding.UTF8.GetBytes(destination.ToUpperInvariant()));
            return BitConverter.ToString(hash);
        }
    }


    private sealed class Release : IComparable<Release>
    {
        private Version version;
        private long build;

        public static Release Read(string directory)
        {
            string path = Path.Combine(directory, ReleaseFile);
            string[] fields = ReadSmallFile(path).Split(new[] { '\r', '\n' }, StringSplitOptions.RemoveEmptyEntries);
            var result = new Release();
            if (fields.Length != 3 || fields[0] != ReleaseHeader || !Version.TryParse(fields[1], out result.version) ||
                result.version.Build < 0 || result.version.Revision >= 0 ||
                !long.TryParse(fields[2], NumberStyles.None, CultureInfo.InvariantCulture, out result.build) || result.build < 1)
                throw new IOException("The release version manifest is invalid: " + path);
            return result;
        }

        public int CompareTo(Release installed)
        {
            int versionOrder = version.CompareTo(installed.version);
            return versionOrder != 0 ? versionOrder : build.CompareTo(installed.build);
        }
    }

    private enum InstallPhase { Copying, Prepared, OldMoved, NewMoved }

    private sealed class InstallJournal
    {
        public InstallPhase Phase;
        public bool Rollback;
        public bool HadInstallation;
        public string DataDir;

        public static InstallJournal Read(string path)
        {
            string[] fields = ReadSmallFile(path).Split('\n');
            var journal = new InstallJournal();
            if (fields.Length != 5 || (fields[0] != JournalHeader && fields[0] != PreviousJournalHeader) ||
                !Enum.TryParse(fields[1], out journal.Phase) || !Enum.IsDefined(typeof(InstallPhase), journal.Phase) ||
                !bool.TryParse(fields[2], out journal.Rollback) || !bool.TryParse(fields[3], out journal.HadInstallation) ||
                journal.Rollback && (!journal.HadInstallation || journal.Phase == InstallPhase.Copying))
                throw new IOException("The interrupted installation journal is invalid: " + path);
            journal.DataDir = fields[4];
            return journal;
        }

        public void Save(string path)
        {
            // An older installer must leave a new transaction alone, even if
            // an interruption temporarily removed the active install folder.
            WriteDurableText(path, JournalHeader + "\n" + Phase + "\n" + Rollback + "\n" + HadInstallation + "\n" + DataDir);
        }
    }

    private sealed class InstallPaths
    {
        public readonly string Destination;
        public readonly string Stage;
        public readonly string Removed;
        public readonly string Previous;
        public readonly string Obsolete;
        public readonly string Journal;

        public InstallPaths(Options options)
        {
            Destination = options.Destination;
            string owner = ".ll-" + InstallIdentity(Destination).Replace("-", "").Substring(0, 16);
            string prefix = Path.Combine(Path.GetDirectoryName(Destination), owner);
            Stage = prefix + ".stage";
            Removed = prefix + ".old";
            Previous = prefix + ".previous";
            Obsolete = prefix + ".obsolete";
            Journal = prefix + ".journal";
            foreach (string path in new[] { Destination, Stage, Removed, Previous, Obsolete, Journal })
            {
                if (IsSameOrBelow(path, options.DataDir) || IsSameOrBelow(options.DataDir, path))
                    throw new IOException("Keep the installation and workspace in separate folders.");
            }
        }
    }

    private static string Install(string source, Options options)
    {
        var paths = new InstallPaths(options);
        RequireOrdinaryDirectories(paths.Destination);
        RequireOrdinaryDirectories(options.DataDir);
        Directory.CreateDirectory(Path.GetDirectoryName(paths.Destination));
        if (File.Exists(paths.Journal))
        {
            var pending = InstallJournal.Read(paths.Journal);
            if (!string.Equals(pending.DataDir, options.DataDir, StringComparison.OrdinalIgnoreCase))
                throw new IOException("Rerun setup with the same workspace path used by the interrupted operation:\n" + pending.DataDir);
            if (pending.Phase == InstallPhase.Copying)
                DiscardStage(paths);
            else
            {
                CompleteInstall(paths, pending, true);
                if (pending.Rollback && options.Rollback)
                    return CleanupObsolete(paths);
            }
        }

        string cleanupNotice = CleanupObsolete(paths);
        bool installed = Directory.Exists(paths.Destination);
        Release current = installed ? ReadInstallation(paths.Destination) : null;
        var journal = new InstallJournal { HadInstallation = installed, Rollback = options.Rollback, DataDir = options.DataDir };
        if (options.Rollback)
        {
            if (!installed || !Directory.Exists(paths.Previous) || ReadInstallation(paths.Previous) == null)
                throw new IOException("No compatible previous version is retained. A legacy installation cannot validate the current workspace.");
            RequireAppClosed(paths.Destination);
            RequireAppClosed(paths.Previous);
            CheckWorkspace(paths.Previous, options.DataDir, true);
        }
        else
        {
            RequireOrdinaryDirectories(source);
            RequireProgramFiles(source);
            Release incoming = Release.Read(source);
            if (current != null)
            {
                int order = incoming.CompareTo(current);
                if (order < 0)
                    throw new IOException("This release is older than the installed version. Use explicit rollback to a compatible retained build.");
                if (order == 0)
                    return cleanupNotice;
            }
            if (installed)
                RequireAppClosed(paths.Destination);
            RequireSlotAbsent(paths.Obsolete);
            RequireSlotAbsent(paths.Stage);
            journal.Phase = InstallPhase.Copying;
            journal.Save(paths.Journal);
            try
            {
                CopyTree(ExtendedPath(source), ExtendedPath(paths.Stage));
                WriteDurableText(Path.Combine(paths.Stage, MarkerFile), MarkerContents);
                CheckWorkspace(paths.Stage, options.DataDir, false);
            }
            catch
            {
                DiscardStage(paths);
                throw;
            }
        }

        journal.Phase = InstallPhase.Prepared;
        journal.Save(paths.Journal);
        CompleteInstall(paths, journal, false);
        return CleanupObsolete(paths);
    }

    private static void CompleteInstall(InstallPaths paths, InstallJournal journal, bool resumed)
    {
        string incoming = journal.Rollback ? paths.Previous : paths.Stage;
        if (journal.Phase == InstallPhase.Prepared)
        {
            RequireManagedBuild(incoming);
            RequireAppClosed(incoming);
            if (resumed)
            {
                CheckPendingSwitch(paths, journal, incoming, true);
                resumed = false;
            }
            if (journal.HadInstallation && Directory.Exists(paths.Destination))
            {
                ReadInstallation(paths.Destination);
                RequireAppClosed(paths.Destination);
                RequireSlotAbsent(paths.Removed);
                MoveDurably(paths.Destination, paths.Removed, false);
                StopAtTestBoundary("old-moved");
            }
            RequireSlotAbsent(paths.Destination);
            if (journal.HadInstallation)
                ReadInstallation(paths.Removed);
            journal.Phase = InstallPhase.OldMoved;
            journal.Save(paths.Journal);
        }
        if (journal.Phase == InstallPhase.OldMoved)
        {
            if (!Directory.Exists(paths.Destination))
            {
                RequireManagedBuild(incoming);
                RequireAppClosed(incoming);
                CheckPendingSwitch(paths, journal, incoming, resumed);
                MoveDurably(incoming, paths.Destination, false);
                StopAtTestBoundary("new-moved");
            }
            RequireSlotAbsent(incoming);
            RequireManagedBuild(paths.Destination);
            journal.Phase = InstallPhase.NewMoved;
            journal.Save(paths.Journal);
        }
        if (journal.HadInstallation && Directory.Exists(paths.Removed))
        {
            ReadInstallation(paths.Removed);
            if (Directory.Exists(paths.Previous))
            {
                ReadInstallation(paths.Previous);
                RequireAppClosed(paths.Previous);
                RequireSlotAbsent(paths.Obsolete);
                MoveDurably(paths.Previous, paths.Obsolete, false);
            }
            MoveDurably(paths.Removed, paths.Previous, false);
            StopAtTestBoundary("previous-moved");
        }
        RequireManagedBuild(paths.Destination);
        if (journal.HadInstallation)
            ReadInstallation(paths.Previous);
        File.Delete(paths.Journal);
    }

    private static void CheckPendingSwitch(InstallPaths paths, InstallJournal journal, string incoming, bool resumed)
    {
        try
        {
            if (resumed)
                CheckWorkspace(incoming, journal.DataDir, journal.Rollback);
            else if (journal.Rollback)
                RequireCompatibleRecordingQueue(incoming, journal.DataDir);
        }
        catch (IOException)
        {
            if (journal.Rollback && !Directory.Exists(paths.Destination) && Directory.Exists(paths.Removed))
            {
                RequireManagedBuild(paths.Removed);
                RequireAppClosed(paths.Removed);
                RequireSlotAbsent(paths.Destination);
                // The old build is still in the rollback slot. Reset the phase
                // before moving the current build back, so either location can
                // be recovered if this restoration is itself interrupted.
                journal.Phase = InstallPhase.Prepared;
                journal.Save(paths.Journal);
                MoveDurably(paths.Removed, paths.Destination, false);
            }
            throw;
        }
    }

    [Conditional("INSTALLER_TEST")]
    private static void StopAtTestBoundary(string boundary)
    {
#if INSTALLER_TEST
        if (Environment.GetEnvironmentVariable("LECTURE_LENS_TEST_SETUP_STOP_AT") == boundary)
            Process.GetCurrentProcess().Kill();
#endif
    }

    private static void CheckWorkspace(string directory, string dataDir, bool rollback)
    {
        var start = new ProcessStartInfo(Path.Combine(directory, "resources", "lecture-lens-core.exe"),
            "--data-dir \"" + dataDir + "\" " + (rollback ? "--check-workspace" : "--prepare-upgrade"));
        start.UseShellExecute = false;
        start.CreateNoWindow = true;
        start.RedirectStandardOutput = true;
        start.RedirectStandardError = true;
        start.StandardErrorEncoding = Encoding.UTF8;
        start.WorkingDirectory = directory;
        using (var process = new Process { StartInfo = start })
        {
            var diagnostics = new StringBuilder();
            process.OutputDataReceived += delegate { };
            process.ErrorDataReceived += (sender, line) => { if (line.Data != null) diagnostics.AppendLine(line.Data); };
            process.Start();
            process.BeginOutputReadLine();
            process.BeginErrorReadLine();
            process.WaitForExit();
            if (process.ExitCode != 0)
                throw new IOException("The workspace cannot be opened by this version.\n\n" + diagnostics.ToString().Trim());
        }
        if (rollback)
            RequireCompatibleRecordingQueue(directory, dataDir);
    }

    private static void RequireCompatibleRecordingQueue(string directory, string dataDir)
    {
        if (ReadSmallFile(Path.Combine(directory, MarkerFile)) != PreviousMarker)
            return;

        string queue = Path.Combine(dataDir, "recording-pending");
        RequireOrdinaryDirectories(queue);
        foreach (string entry in Directory.Exists(queue) ? Directory.EnumerateFileSystemEntries(queue) : new string[0])
        {
            if (RecordingDraft.IsMatch(Path.GetFileName(entry)))
                throw PendingRecordingRollbackError();
        }

        string core = Path.Combine(queue, "core");
        RequireOrdinaryDirectories(core);
        if (Directory.Exists(core))
        {
            foreach (string entry in Directory.EnumerateFileSystemEntries(core))
                throw PendingRecordingRollbackError();
        }
    }

    private static IOException PendingRecordingRollbackError()
    {
        return new IOException("This previous build cannot recover the pending recordings. Open a current build to finish recovering them before rolling back.");
    }

    private static bool IsManagedMarker(string marker)
    {
        return marker == MarkerContents || marker == PreviousMarker;
    }

    private static Release ReadInstallation(string directory)
    {
        RequireOrdinaryDirectories(directory);
        string marker = ReadSmallFile(Path.Combine(directory, MarkerFile));
        if (!IsManagedMarker(marker) && marker != LegacyMarker)
            throw new IOException("The installation folder is not managed by LectureLens Setup: " + directory);
        RequireProgramFiles(directory);
        return IsManagedMarker(marker) ? Release.Read(directory) : null;
    }

    private static void RequireManagedBuild(string directory)
    {
        if (ReadInstallation(directory) == null)
            throw new IOException("The staged program has no compatible version manifest: " + directory);
    }

    private static void RequireProgramFiles(string directory)
    {
        string resources = Path.Combine(directory, "resources");
        RequireOrdinaryDirectories(Path.Combine(resources, "app"));
        foreach (string path in new[] { Path.Combine(directory, Executable), Path.Combine(resources, "lecture-lens-core.exe"),
            Path.Combine(resources, "app", "package.json") })
        {
            var info = new FileInfo(path);
            if (!info.Exists || (info.Attributes & FileAttributes.ReparsePoint) != 0)
                throw new IOException("A required LectureLens program file is missing or linked: " + path);
        }
    }

    private static string ReadSmallFile(string path)
    {
        var info = new FileInfo(path);
        if (!info.Exists || (info.Attributes & FileAttributes.ReparsePoint) != 0 || info.Length > 4096)
            throw new IOException("The required setup metadata is missing or invalid: " + path);
        return File.ReadAllText(path);
    }

    private static void RequireSlotAbsent(string path)
    {
        try { File.GetAttributes(path); }
        catch (FileNotFoundException) { return; }
        catch (DirectoryNotFoundException) { return; }
        throw new IOException("Another file or folder occupies a setup path: " + path);
    }

    private static void MoveDurably(string source, string destination, bool replace)
    {
        if (!MoveFileEx(ExtendedPath(source), ExtendedPath(destination), WriteThrough | (replace ? ReplaceExisting : 0)))
            throw new IOException("Setup could not move " + source + " to " + destination,
                new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error()));
    }

    private static void WriteDurableText(string path, string value)
    {
        string temporary = path + ".tmp";
        if (File.Exists(temporary) && (File.GetAttributes(temporary) & FileAttributes.ReparsePoint) != 0)
            throw new IOException("Setup metadata cannot be a linked file: " + temporary);
        byte[] bytes = new UTF8Encoding(false).GetBytes(value);
        using (var output = new FileStream(temporary, FileMode.Create, FileAccess.Write, FileShare.None))
        {
            output.Write(bytes, 0, bytes.Length);
            output.Flush(true);
        }
        MoveDurably(temporary, path, true);
    }

    private static void DiscardStage(InstallPaths paths)
    {
        if (!DeleteTemporaryDirectory(paths.Stage))
            throw new IOException("Setup could not clear the interrupted copy. Rerun setup after the folder is available:\n" + paths.Stage);
        File.Delete(paths.Journal);
    }

    private static string CleanupObsolete(InstallPaths paths)
    {
        if (!Directory.Exists(paths.Obsolete))
            return null;
        RequireOrdinaryDirectories(paths.Obsolete);
        string marker = Path.Combine(paths.Obsolete, MarkerFile);
        if (File.Exists(marker))
        {
            string value = ReadSmallFile(marker);
            if (!IsManagedMarker(value) && value != LegacyMarker)
                throw new IOException("The obsolete program folder is not managed by LectureLens Setup: " + paths.Obsolete);
        }
        else if (Directory.GetFileSystemEntries(paths.Obsolete).Length != 0)
            throw new IOException("The obsolete program folder is not managed by LectureLens Setup: " + paths.Obsolete);
        RequireAppClosed(paths.Obsolete);
        try
        {
            foreach (string path in Directory.EnumerateFileSystemEntries(ExtendedPath(paths.Obsolete)))
            {
                if (Path.GetFileName(path).Equals(MarkerFile, StringComparison.OrdinalIgnoreCase))
                    continue;
                if ((File.GetAttributes(path) & FileAttributes.Directory) != 0)
                    DeleteOwnedTree(path);
                else
                    File.Delete(path);
            }
            File.Delete(marker);
            Directory.Delete(paths.Obsolete);
            return null;
        }
        catch (IOException) { return "The obsolete program files are at:\n" + paths.Obsolete; }
        catch (UnauthorizedAccessException) { return "The obsolete program files are at:\n" + paths.Obsolete; }
    }

    private static string ExtendedPath(string absolutePath)
    {
        if (absolutePath.StartsWith(@"\\", StringComparison.Ordinal))
            return @"\\?\UNC\" + absolutePath.Substring(2);
        return @"\\?\" + absolutePath;
    }

    private static void RequireOrdinaryDirectories(string path)
    {
        for (var directory = new DirectoryInfo(path); directory != null; directory = directory.Parent)
        {
            FileAttributes attributes;
            try { attributes = File.GetAttributes(directory.FullName); }
            catch (FileNotFoundException) { continue; }
            catch (DirectoryNotFoundException) { continue; }
            if ((attributes & FileAttributes.Directory) == 0 || (attributes & FileAttributes.ReparsePoint) != 0)
                throw new IOException("Setup requires an ordinary folder: " + directory.FullName);
        }
    }

    private static void RequireAppClosed(string destination)
    {
        foreach (Process process in Process.GetProcessesByName(AppName))
        {
            using (process)
            {
                string image;
                try { image = process.MainModule.FileName; }
                catch (InvalidOperationException) { continue; }
                catch (System.ComponentModel.Win32Exception) { continue; }
                if (IsSameOrBelow(image, destination))
                    throw new IOException("Close LectureLens before updating this installation.");
            }
        }
    }

    private static void CopyTree(string source, string destination)
    {
        Directory.CreateDirectory(destination);
        foreach (string path in Directory.EnumerateFileSystemEntries(source))
        {
            string target = Path.Combine(destination, Path.GetFileName(path));
            FileAttributes attributes = File.GetAttributes(path);
            if ((attributes & FileAttributes.ReparsePoint) != 0)
                throw new IOException("The release contains a linked file or folder: " + path);
            if ((attributes & FileAttributes.Directory) != 0)
                CopyTree(path, target);
            else
            {
                File.Copy(path, target);
                StopAtTestBoundary("copying");
            }
        }
    }

    private static bool DeleteTemporaryDirectory(string path)
    {
        if (!Directory.Exists(path))
            return true;
        try
        {
            if ((File.GetAttributes(path) & FileAttributes.ReparsePoint) != 0)
                return false;
            DeleteOwnedTree(ExtendedPath(path));
            return true;
        }
        catch (IOException) { return false; }
        catch (UnauthorizedAccessException) { return false; }
    }

    private static void DeleteOwnedTree(string path)
    {
        if ((File.GetAttributes(path) & FileAttributes.ReparsePoint) == 0)
        {
            foreach (string child in Directory.EnumerateFileSystemEntries(path))
            {
                if ((File.GetAttributes(child) & FileAttributes.Directory) != 0)
                    DeleteOwnedTree(child);
                else
                    File.Delete(child);
            }
        }
        Directory.Delete(path, false);
    }

    private static void OfferLaunch(string destination, string cleanupNotice)
    {
        string executable = Path.Combine(destination, Executable);
        string status = "LectureLens was installed for your Windows account.";
        try { CreateShortcut(executable, destination); }
        catch (Exception error) { status += "\n\nCould not create the Start menu shortcut: " + error.Message; }
        if (cleanupNotice != null)
            status += "\n\n" + cleanupNotice;
        if (MessageBox.Show(status + "\n\nOpen LectureLens now?", InstallerTitle,
            MessageBoxButtons.YesNo, MessageBoxIcon.Information) == DialogResult.Yes)
        {
            try { Process.Start(new ProcessStartInfo(executable) { WorkingDirectory = destination }); }
            catch (Exception error) { MessageBox.Show(error.Message, InstallerTitle, MessageBoxButtons.OK, MessageBoxIcon.Error); }
        }
    }

    private static void CreateShortcut(string executable, string destination)
    {
        string programs = Environment.GetFolderPath(Environment.SpecialFolder.Programs);
        Directory.CreateDirectory(programs);
        string path = Path.Combine(programs, AppName + ".lnk");
        dynamic shell = Activator.CreateInstance(Type.GetTypeFromProgID("WScript.Shell", true));
        try
        {
            dynamic shortcut = shell.CreateShortcut(path);
            try
            {
                if (File.Exists(path) && !string.Equals((string)shortcut.TargetPath, executable, StringComparison.OrdinalIgnoreCase))
                    throw new IOException("A shortcut with this name already points to another program.");
                shortcut.TargetPath = executable;
                shortcut.WorkingDirectory = destination;
                shortcut.Description = "LectureLens";
                shortcut.Save();
            }
            finally { Marshal.FinalReleaseComObject(shortcut); }
        }
        finally { Marshal.FinalReleaseComObject(shell); }
    }
}
