package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.description.ReadDescription;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.DynamicTest;
import org.junit.jupiter.api.TestFactory;
import org.junit.jupiter.api.io.TempDir;

/**
 * Each limit of {@link Limits} from both sides: the fixture at the limit is generated and compiled
 * at {@code --release 17}; the one past it is refused before anything is written, the refusal
 * naming the type or method.
 */
class LimitsTest {
  @TempDir
  Path work;

  @TestFactory
  List<DynamicTest> bothSidesOfEachLimit() {
    List<DynamicTest> tests = new ArrayList<>();
    Path kept = Path.of("target/limit-fixtures");
    for (LimitFixtures.Fixture fixture : LimitFixtures.all()) {
      tests.add(DynamicTest.dynamicTest(fixture.name(), () -> {
        Files2.write(kept.resolve(fixture.name() + ".interface.json"), fixture.bytes());
        ReadDescription read = Files2.read(fixture.bytes());
        JavaFile.Options options = new JavaFile.Options("limits", false, fixture.name() + ".interface.json");
        if (fixture.refusal() != null) {
          Refusal refusal = assertThrows(Refusal.class, () -> JavaFile.write(read, fixture.bytes(), options));
          assertTrue(refusal.getMessage().contains(fixture.refusal()), refusal.getMessage());
          System.out.println("limits: " + fixture.name() + " refused: " + refusal.getMessage());
          return;
        }
        String text = JavaFile.write(read, fixture.bytes(), options);
        String file = "limits/" + read.description().name() + ".java";
        Javac.Result result = Javac.compile(Files.createDirectories(work.resolve(fixture.name())), Map.of(file, text));
        assertTrue(result.success(), fixture.name() + " does not compile:\n" + result.diagnostics());
        assertEquals("", result.diagnostics(), "warnings");
        System.out.println("limits: " + fixture.name() + " compiles: " + fixture.bytes().length + " description bytes, "
            + text.getBytes(StandardCharsets.UTF_8).length + " Java bytes");
      }));
    }
    return tests;
  }

  @TestFactory
  List<DynamicTest> longTextsArePiecesBelowTheConstantLimit() {
    List<DynamicTest> tests = new ArrayList<>();
    for (String text : List.of("a".repeat(130_001), "\u20ac".repeat(40_000), "\ud83d\ude00".repeat(30_000), "\u0000".repeat(40_000), "")) {
      tests.add(DynamicTest.dynamicTest(text.isEmpty() ? "empty" : text.substring(0, 1) + "x" + text.length(), () -> {
        List<String> pieces = JavaText.pieces(text, JavaText.PIECE_BYTES);
        assertEquals(text, String.join("", pieces));
        for (String piece : pieces) {
          int bytes = 0;
          for (char c : piece.toCharArray()) {
            bytes += c != 0 && c < 0x80 ? 1 : c < 0x800 ? 2 : 3;
          }
          assertTrue(bytes <= JavaText.PIECE_BYTES, "a piece of " + bytes + " bytes");
          assertTrue(piece.isEmpty() || !Character.isLowSurrogate(piece.charAt(0)), "a piece begins inside a pair");
        }
      }));
    }
    return tests;
  }
}
