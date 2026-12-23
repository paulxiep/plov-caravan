package caravan.rpc.internal.settings;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

import caravan.rpc.Repository;
import caravan.rpc.json.JsonValue;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.junit.jupiter.api.Test;

/**
 * The shared start-up vectors ({@code conformance/vectors/startup.json}): the 16 casing cases and
 * the 135 resolve cases, read directly and run against the pure resolver. A snapshot's top-level
 * keys that a case gives are compared deeply; keys it does not give are not compared (§12).
 */
class ResolveVectorsTest {
  private static final JsonValue.ObjectValue VECTORS = Repository.json(Repository.ROOT.resolve("conformance/vectors/startup.json"));

  private static List<JsonValue> list(JsonValue.ObjectValue object, String name) {
    JsonValue value = object.members().get(name);
    return value == null ? List.of() : ((JsonValue.ArrayValue) value).items();
  }

  private static JsonValue.ObjectValue object(JsonValue value) {
    return (JsonValue.ObjectValue) value;
  }

  private static String text(JsonValue value) {
    return ((JsonValue.StringValue) value).value();
  }

  private static List<String> texts(JsonValue value) {
    List<String> out = new ArrayList<>();
    for (JsonValue item : ((JsonValue.ArrayValue) value).items()) {
      out.add(text(item));
    }
    return out;
  }

  private static Long number(JsonValue value) {
    return value == null ? null : (long) ((JsonValue.NumberValue) value).value();
  }

  @Test
  void theVectorsAreTheOnesThisSuiteWasWrittenFor() {
    assertEquals("build.caravanserai.rpc.startup-vectors", Repository.string(VECTORS, "format"));
    assertEquals(2, Repository.integer(VECTORS, "wireVersion"));
    assertEquals(16, list(VECTORS, "casing").size());
    List<JsonValue> resolve = list(VECTORS, "resolve");
    assertEquals(135, resolve.size());
    Map<String, Integer> byPhaseAndRuntime = new TreeMap<>();
    for (JsonValue vector : resolve) {
      String key = text(object(vector).members().get("phase")) + "/" + text(object(vector).members().get("runtime"));
      byPhaseAndRuntime.merge(key, 1, Integer::sum);
    }
    assertEquals(Map.of("client/process", 81, "serve/process", 44, "serve/function", 9, "client/function", 1), byPhaseAndRuntime);
  }

  @Test
  void casing() {
    int ran = 0;
    for (JsonValue item : list(VECTORS, "casing")) {
      JsonValue.ObjectValue c = object(item);
      assertEquals(text(c.members().get("suffix")), Resolver.settingSuffix(text(c.members().get("interface"))), text(c.members().get("interface")));
      ran++;
    }
    assertEquals(16, ran);
    System.out.println("startup casing: " + ran + " of 16 passed");
  }

  static Resolver.Input inputOf(JsonValue.ObjectValue vector) {
    Map<String, String> settings = new LinkedHashMap<>();
    for (Map.Entry<String, JsonValue> entry : object(vector.members().get("settings")).members().entrySet()) {
      settings.put(entry.getKey(), text(entry.getValue()));
    }
    List<Resolver.Registration> registrations = new ArrayList<>();
    for (JsonValue item : list(vector, "registrations")) {
      Map<String, JsonValue> r = object(item).members();
      JsonValue version = r.get("version");
      registrations.add(new Resolver.Registration(text(r.get("interface")), r.get("provided") == JsonValue.BooleanValue.TRUE,
          version instanceof JsonValue.StringValue ? text(version) : null));
    }
    Map<String, Resolver.ClientArguments> clients = new LinkedHashMap<>();
    Resolver.ServeArguments serve = null;
    Resolver.MountArguments mount = null;
    JsonValue explicit = vector.members().get("explicit");
    if (explicit != null) {
      Map<String, JsonValue> e = object(explicit).members();
      if (e.containsKey("clients")) {
        for (Map.Entry<String, JsonValue> client : object(e.get("clients")).members().entrySet()) {
          Map<String, JsonValue> c = object(client.getValue()).members();
          clients.put(client.getKey(), new Resolver.ClientArguments(c.containsKey("url") ? text(c.get("url")) : null,
              c.containsKey("token") ? text(c.get("token")) : null, number(c.get("timeout_ms"))));
        }
      }
      if (e.containsKey("serve")) {
        Map<String, JsonValue> s = object(e.get("serve")).members();
        Long port = number(s.get("port"));
        serve = new Resolver.ServeArguments(s.containsKey("interfaces") ? texts(s.get("interfaces")) : null, port == null ? null : port.intValue(),
            s.containsKey("host") ? text(s.get("host")) : null, number(s.get("maxBodyBytes")));
      }
      if (e.containsKey("mount")) {
        Map<String, JsonValue> m = object(e.get("mount")).members();
        mount = new Resolver.MountArguments(m.containsKey("interfaces") ? texts(m.get("interfaces")) : null);
      }
    }
    JsonValue serving = vector.members().get("serving");
    return new Resolver.Input(settings, text(vector.members().get("runtime")).equals("function") ? Resolver.Runtime.FUNCTION : Resolver.Runtime.PROCESS,
        text(vector.members().get("phase")).equals("serve") ? Resolver.Phase.SERVE : Resolver.Phase.CLIENT, registrations, clients, serve, mount,
        serving == null ? null : texts(serving));
  }

  @Test
  void resolve() {
    int passed = 0;
    List<String> failures = new ArrayList<>();
    for (JsonValue item : list(VECTORS, "resolve")) {
      JsonValue.ObjectValue vector = object(item);
      String id = text(vector.members().get("id"));
      Map<String, JsonValue> expect = object(vector.members().get("expect")).members();
      Resolver.Resolution result = Resolver.resolve(inputOf(vector));
      String problem = null;
      if (text(expect.get("outcome")).equals("refusal")) {
        if (!(result instanceof Resolver.Refused)) {
          problem = "expected the refusal " + text(expect.get("code")) + ", got a snapshot";
        } else {
          Resolver.Refusal refusal = ((Resolver.Refused) result).refusal();
          if (!refusal.code().equals(text(expect.get("code"))) || !refusal.names().equals(texts(expect.get("names")))) {
            problem = "expected " + text(expect.get("code")) + " " + texts(expect.get("names")) + ", got " + refusal.code() + " " + refusal.names();
          }
        }
      } else if (result instanceof Resolver.Refused) {
        problem = "refused: " + ((Resolver.Refused) result).refusal().line();
      } else {
        Map<String, JsonValue> actual = object(((Resolver.Resolved) result).snapshot().toJson()).members();
        for (Map.Entry<String, JsonValue> key : object(expect.get("snapshot")).members().entrySet()) {
          if (!key.getValue().equals(actual.get(key.getKey()))) {
            problem = "snapshot." + key.getKey() + ": expected " + key.getValue() + ", got " + actual.get(key.getKey());
            break;
          }
        }
      }
      if (problem == null) {
        passed++;
      } else {
        failures.add(id + ": " + problem);
      }
    }
    System.out.println("startup resolve: " + passed + " of 135 passed");
    if (!failures.isEmpty()) {
      fail(failures.size() + " resolve cases failed:\n" + String.join("\n", failures));
    }
    assertEquals(135, passed);
  }

  @Test
  void theFunctionCasesAreResolvedAsData() {
    // Ten cases speak of a function: nine resolve under a function adapter, which this SDK does not
    // have, and one resolves a function callee, which a call refuses before any I/O.
    int functionCallees = 0;
    for (JsonValue item : list(VECTORS, "resolve")) {
      Resolver.Resolution result = Resolver.resolve(inputOf(object(item)));
      if (result instanceof Resolver.Resolved) {
        for (Snapshot.Callee callee : ((Resolver.Resolved) result).snapshot().callees().values()) {
          functionCallees += callee instanceof Snapshot.Callee.Function ? 1 : 0;
        }
      }
    }
    assertTrue(functionCallees > 0, "no case resolves a function callee");
  }

  @Test
  void addressesTheVectorsLeaveOut() {
    assertEquals(new Addresses.BaseAddress("http", "[::1]", 9000), Addresses.parseBaseAddress("http://[::1]:9000/"));
    assertNull(Addresses.parseBaseAddress("http://billing:9000\n"));
    assertNull(Addresses.parseBaseAddress("http://billing:0"));
    assertNull(Addresses.parseBaseAddress("http://billing/path"));
    assertNull(Addresses.parseBaseAddress("http://1.2.3.256"));
    assertEquals("0x7f.1", Addresses.parseBaseAddress("http://0x7f.1").host());
    assertTrue(Addresses.isIPv6("::ffff:1.2.3.4"));
    assertFalse(Addresses.isIPv6("1::2::3"));
    assertEquals(-1, Addresses.parsePort("08080"));
    assertEquals(new Addresses.BindAddress("[::]", 9000), Addresses.parseBindAddress("[::]:9000"));
    assertEquals("caravan-rpc: refused: peers-invalid: A,B", new Resolver.Refusal("peers-invalid", List.of("B", "A", "B")).line());
  }
}
