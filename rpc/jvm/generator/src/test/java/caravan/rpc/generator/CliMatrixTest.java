package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The command line, run through {@code /bin/sh} as an author runs it, and the classes it writes,
 * compiled and loaded with their handle read: the packages the JVM refuses, refused before any
 * write in {@code generate} and {@code --check}; packages it loads, a {@code $} included, generated,
 * checked, loaded and replayed from both commands the generator hands out; and which file that is
 * there the generator takes for its own.
 */
class CliMatrixTest {
  @TempDir
  Path work;

  @TempDir
  Path tools;

  private Path bin;

  /** Set while every command runs: a {@code $orders} the shell expanded would show as {@code EXPANDED}. */
  private static final Map<String, String> ENV = Map.of("orders", "EXPANDED");

  @BeforeEach
  void script() throws IOException {
    bin = Shell.bin(tools);
  }

  private Shell.Run sh(Path directory, String command) throws IOException, InterruptedException {
    return Shell.run(bin, directory, command, ENV);
  }

  private static void billing(Path dir) throws IOException {
    Files.createDirectories(dir);
    Files.write(dir.resolve("billing.interface.json"), Files2.bytes(Files2.BILLING));
  }

  private static String text(Path file) throws IOException {
    return Files.readString(file, StandardCharsets.UTF_8);
  }

  // ----- packages the JVM refuses -----

  @Test
  void aSourceRootIsNotAPackage() throws Exception {
    Path root = work.resolve("app/src/main/java");
    billing(root);
    Map<String, String> before = Files2.snapshot(work);
    for (String check : List.of("", "--check ")) {
      Shell.Run refused = sh(root, "caravan-rpc-generator generate " + check + "billing.interface.json");
      assertEquals(1, refused.status(), check);
      assertTrue(refused.said().contains("billing.interface.json: the package would be the output directory's name, java, which is in the package java,"
          + " where the JVM loads no class but its own (Prohibited package name)"), refused.said());
      assertTrue(refused.said().contains(". is a source root: generate into the package's own directory under it (--output orders) or pass --package <name>"),
          refused.said());
      assertEquals(before, Files2.snapshot(work), check + "wrote");
    }
    // From the project's directory, the message names the directory as given.
    Shell.Run fromProject = sh(work.resolve("app"), "caravan-rpc-generator generate src/main/java/billing.interface.json");
    assertEquals(1, fromProject.status());
    assertTrue(fromProject.said().contains("src/main/java is a source root: generate into the package's own directory under it (--output src/main/java/orders)"),
        fromProject.said());
    // The way out the message gives works: the package's own directory, or --package.
    assertEquals(0, sh(root, "caravan-rpc-generator generate --package orders billing.interface.json").status());
    assertTrue(text(root.resolve("Billing.java")).contains("\npackage orders;\n"));
    assertEquals("[Wagon[Billing@2.0.0]]", load("orders", root.resolve("Billing.java")).toString());
  }

  @Test
  void anExplicitPackageInJavaIsAUsageError() throws Exception {
    Path inputs = work.resolve("inputs");
    billing(inputs);
    Files.createDirectories(work.resolve("outputs"));
    Map<String, String> before = Files2.snapshot(work);
    for (String pkg : List.of("java.orders", "java")) {
      for (String check : List.of("", "--check ")) {
        Shell.Run refused = sh(work, "caravan-rpc-generator generate " + check + "--package " + pkg + " --output outputs inputs/billing.interface.json");
        assertEquals(2, refused.status(), pkg + " " + check);
        assertTrue(refused.said().contains("--package " + pkg + " is in the package java, where the JVM loads no class but its own"), refused.said());
        assertTrue(refused.said().contains("name another package, such as --package orders"), refused.said());
        assertEquals(before, Files2.snapshot(work), pkg + " " + check + "wrote");
      }
    }
  }

  // ----- packages the JVM loads -----

  /** Compiles {@code file} in {@code pkg} and loads it (through {@link Javac}, which reads each generated file's handle). */
  private List<String> load(String pkg, Path file) throws IOException {
    Javac.Result result = Javac.compile(Files.createTempDirectory(work, "javac"), Map.of(pkg.replace('.', '/') + "/Billing.java", text(file)));
    assertTrue(result.success(), result.diagnostics());
    assertEquals("", result.diagnostics(), "warnings");
    return result.handles();
  }

  @Test
  void eachLoadablePackageIsGeneratedCheckedLoadedAndReplayed() throws Exception {
    for (String pkg : List.of("javax.orders", "javafx.orders", "org.java.orders", "orders", "org.b$orders", "$orders")) {
      for (boolean caller : new boolean[] {false, true}) {
        Path tree = work.resolve((caller ? "c" : "p") + Integer.toHexString(pkg.hashCode()));
        billing(tree.resolve("inputs"));
        Files.createDirectories(tree.resolve("outputs"));
        Path file = tree.resolve("outputs/Billing.java");
        String role = caller ? "--caller " : "";
        String asked = "caravan-rpc-generator generate " + role + "--package " + Command.shellWord(pkg) + " --output outputs inputs/billing.interface.json";
        assertEquals(0, sh(tree, asked).status(), pkg);
        assertTrue(text(file).startsWith(Command.FIRST_LINE_START + "caravan-rpc-generator generate " + role + "--package " + Command.shellWord(pkg)
            + " --output . ../inputs/billing.interface.json\npackage " + pkg + ";\n"), text(file).substring(0, 200));
        assertEquals(0, sh(tree, asked.replace(" generate ", " generate --check ")).status(), pkg);
        assertEquals(List.of((caller ? "Caller" : "Wagon") + "[Billing@2.0.0]"), load(pkg, file), pkg);
        byte[] good = Files.readAllBytes(file);

        // The first line, from the file's directory: an edit below it is written over, and only this file changes.
        Files.writeString(file, text(file) + "// an edit\n", StandardCharsets.UTF_8);
        Map<String, String> before = Files2.snapshot(tree);
        assertEquals(0, sh(tree.resolve("outputs"), Shell.firstLineCommand(file)).status(), pkg);
        assertArrayEquals(good, Files.readAllBytes(file), pkg + ": the first line's command");
        assertEquals(List.of("outputs/Billing.java"), ReplayTest.changed(before, Files2.snapshot(tree)), pkg);
        assertFalse(Files.exists(tree.resolve("inputs/Billing.java")), pkg);

        // The diagnostic's command, from the directory the generator was run in.
        Files.writeString(file, text(file) + "// an edit\n", StandardCharsets.UTF_8);
        Shell.Run differs = sh(tree, asked.replace(" generate ", " generate --check "));
        assertEquals(1, differs.status(), pkg);
        String suggested = Shell.suggested(differs.said());
        assertEquals(asked, suggested, pkg);
        before = Files2.snapshot(tree);
        assertEquals(0, sh(tree, suggested).status(), pkg);
        assertArrayEquals(good, Files.readAllBytes(file), pkg + ": the diagnostic's command");
        assertEquals(List.of("outputs/Billing.java"), ReplayTest.changed(before, Files2.snapshot(tree)), pkg);
      }
    }
  }

  // ----- which file is the generator's own -----

  @Test
  void aFileIsTheGeneratorsOwnOnlyWhenItsFirstLineIsTheOneItsOwnLinesGive() throws Exception {
    billing(work.resolve("inputs"));
    Files.createDirectories(work.resolve("outputs"));
    Path file = work.resolve("outputs/Billing.java");
    String generate = "caravan-rpc-generator generate --package orders --output outputs inputs/billing.interface.json";
    assertEquals(0, sh(work, generate).status());

    // A package change: the old file is the generator's, and is written in the new package.
    String changed = "caravan-rpc-generator generate --package org.changed --output outputs inputs/billing.interface.json";
    assertEquals(0, sh(work, changed).status());
    assertTrue(text(file).contains("\npackage org.changed;\n"));
    assertEquals(List.of("Wagon[Billing@2.0.0]"), load("org.changed", file));
    String original = text(file);

    // First lines that are not the command this file's own package line and marker give: the author's.
    Map<String, String> cases = Map.of(
        "another command", original.replaceFirst(" generate ", " generateOther "),
        "another description", original.replaceFirst("billing\\.interface\\.json\n", "other.interface.json\n"),
        "the caller's command on a provider's marker", original.replaceFirst(" generate ", " generate --caller "),
        "another package line", original.replaceFirst("\npackage org\\.changed;\n", "\npackage org.other;\n"),
        "a package line that is not the generator's", original.replaceFirst("\npackage org\\.changed;\n", "\npackage  org.changed ;\n"));
    for (Map.Entry<String, String> c : cases.entrySet()) {
      Files.writeString(file, c.getValue() + "// an edit\n", StandardCharsets.UTF_8);
      byte[] kept = Files.readAllBytes(file);
      for (String command : List.of(changed, changed.replace(" generate ", " generate --check "))) {
        Shell.Run refused = sh(work, command);
        assertEquals(1, refused.status(), c.getKey() + ": " + command);
        assertTrue(refused.said().contains("outputs/Billing.java: its first line is not the command its package line and marker give"), refused.said());
        assertArrayEquals(kept, Files.readAllBytes(file), c.getKey());
      }
    }

    // In a batch, a file refused this way stops every write, a new file's included.
    Files.writeString(work.resolve("inputs/audit.interface.json"), Files2.text(Files2.BILLING).replace("\"name\": \"Billing\"", "\"name\": \"Audit\""),
        StandardCharsets.UTF_8);
    Map<String, String> before = Files2.snapshot(work);
    Shell.Run batch = sh(work, "caravan-rpc-generator generate --package org.changed --output outputs inputs/audit.interface.json inputs/billing.interface.json");
    assertEquals(1, batch.status());
    assertEquals(before, Files2.snapshot(work), "a refused batch wrote");

    // The controls: no generator's line at all, and a marker of the other binding.
    Files.writeString(file, "// Handwritten\n" + original.substring(original.indexOf('\n') + 1), StandardCharsets.UTF_8);
    byte[] kept = Files.readAllBytes(file);
    Shell.Run missing = sh(work, changed);
    assertEquals(1, missing.status());
    assertTrue(missing.said().contains("not written by caravan-rpc-generator (its first line is not the generator's)"), missing.said());
    assertArrayEquals(kept, Files.readAllBytes(file));
    Files.writeString(file, original, StandardCharsets.UTF_8);
    Shell.Run role = sh(work, changed.replace(" generate ", " generate --caller "));
    assertEquals(1, role.status());
    assertTrue(role.said().contains("a provider binding of Billing is there; a provider binding and a caller binding of one interface cannot share a directory"),
        role.said());
    assertEquals(original, text(file));
  }
}
