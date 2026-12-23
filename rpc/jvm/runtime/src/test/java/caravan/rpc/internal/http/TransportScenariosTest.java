package caravan.rpc.internal.http;

import static org.junit.jupiter.api.Assertions.assertNull;

import java.util.stream.Stream;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.DynamicTest;
import org.junit.jupiter.api.TestFactory;

/**
 * Every transport scenario in the test JVM, which is a clean one: no JDK HTTP property was set
 * and no JDK HTTP client has run. {@link HostileJvmTest} runs the same scenarios in a JVM that was
 * started with the retry properties and warmed.
 */
class TransportScenariosTest {
  private static Env env;

  @BeforeAll
  static void aCleanJvm() throws Exception {
    for (String key : ScenarioMain.RETRY_KEYS) {
      assertNull(System.getProperty(key), key + " is set: this is not a clean JVM");
    }
    env = new Env("clean");
  }

  @TestFactory
  Stream<DynamicTest> everyScenarioInACleanJvm() {
    return Scenarios.all().stream()
        .map(
            s ->
                DynamicTest.dynamicTest(
                    s.name(),
                    () -> {
                      try {
                        System.out.println(Scenarios.line(env, s.name(), true, s.body().run(env)));
                      } catch (Throwable t) {
                        System.out.println(Scenarios.line(env, s.name(), false, String.valueOf(t)));
                        throw t;
                      }
                    }));
  }
}
