package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.description.DeclaredError;
import caravan.rpc.description.Description;
import caravan.rpc.description.Method;
import caravan.rpc.description.NamedType;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Random;
import java.util.Set;
import java.util.TreeMap;
import org.junit.jupiter.api.Test;

/** The names rules: members, enum constants and nested types, by example and by property over generated names. */
class NamesTest {
  @Test
  void membersTakeAnUnderscoreWhereJavaWouldRefuseThem() {
    assertEquals("class_", JavaNames.method("class"));
    assertEquals("goto_", JavaNames.method("goto"));
    assertEquals("true_", JavaNames.method("true"));
    assertEquals("null_", JavaNames.method("null"));
    // Contextual words and Object's method names are legal method names: every generated method overloads.
    assertEquals("yield", JavaNames.method("yield"));
    assertEquals("record", JavaNames.method("record"));
    assertEquals("var", JavaNames.method("var"));
    assertEquals("toString", JavaNames.method("to_string"));
    assertEquals("getClass", JavaNames.method("get_class"));
    assertEquals("wait", JavaNames.method("wait"));
    assertEquals("of", JavaNames.method("of"));
    // Parameters and fields: also record-forbidden names, the factory's name and the package roots.
    for (String[] pair : new String[][] {
        {"class", "class_"}, {"to_string", "toString_"}, {"hash_code", "hashCode_"}, {"get_class", "getClass_"},
        {"notify_all", "notifyAll_"}, {"clone", "clone_"}, {"finalize", "finalize_"}, {"wait", "wait_"}, {"notify", "notify_"},
        {"of", "of_"}, {"java", "java_"}, {"caravan", "caravan_"}, {"with_x", "withX"}, {"x", "x"}, {"user_id", "userId"},
        {"yield", "yield"}, {"record", "record"}, {"equals", "equals"}}) {
      assertEquals(pair[1], JavaNames.member(pair[0]), pair[0]);
    }
  }

  @Test
  void enumConstantsByExample() {
    assertEquals("IN_x00002dPROGRESS", JavaNames.enumConstant("in-progress"));
    assertEquals("A_x00002dB", JavaNames.enumConstant("a-b"));
    assertEquals("A_B", JavaNames.enumConstant("a_b"));
    assertEquals("_x000041__x000042", JavaNames.enumConstant("A_B"));
    assertEquals("x", JavaNames.enumConstant(""));
    assertEquals("x9", JavaNames.enumConstant("9"));
    assertEquals("x_", JavaNames.enumConstant("_"));
    assertEquals("__", JavaNames.enumConstant("__"));
    assertEquals("X", JavaNames.enumConstant("x"));
    assertEquals("_x000058", JavaNames.enumConstant("X"));
    assertEquals("_x0000e9T_x0000e9", JavaNames.enumConstant("\u00e9t\u00e9"));
    assertEquals("_x01f600", JavaNames.enumConstant("\ud83d\ude00"));
    // Naive upper snake case would send these six to fewer names.
    Set<String> six = new HashSet<>();
    for (String wire : List.of("a-b", "a_b", "A_B", "a b", "A-B", "a__b")) {
      six.add(JavaNames.enumConstant(wire));
    }
    assertEquals(6, six.size(), six.toString());
  }

  /** The inverse of the enum-constant rule: it exists, so the rule is injective. */
  private static String decode(String name) {
    StringBuilder out = new StringBuilder();
    int i = name.startsWith("x") ? 1 : 0;
    while (i < name.length()) {
      char c = name.charAt(i);
      if (c == '_' && i + 1 < name.length() && name.charAt(i + 1) == 'x') {
        out.appendCodePoint(Integer.parseInt(name.substring(i + 2, i + 8), 16));
        i += 8;
      } else if (c >= 'A' && c <= 'Z') {
        out.append((char) (c - 'A' + 'a'));
        i++;
      } else if ((c >= '0' && c <= '9') || c == '_') {
        out.append(c);
        i++;
      } else {
        throw new AssertionError("a constant name holds " + c + ": " + name);
      }
    }
    return out.toString();
  }

  private static boolean isIdentifier(String name) {
    if (name.isEmpty() || !Character.isJavaIdentifierStart(name.codePointAt(0)) || JavaNames.RESERVED_WORDS.contains(name)) {
      return false;
    }
    return name.codePoints().allMatch(Character::isJavaIdentifierPart);
  }

  private static void checkConstants(Iterable<String> wires, Map<String, String> seen) {
    for (String wire : wires) {
      String name = JavaNames.enumConstant(wire);
      assertTrue(isIdentifier(name), "not an identifier: " + name + " for " + wire);
      assertEquals(wire, decode(name), "round trip of " + name);
      String earlier = seen.put(name, wire);
      assertTrue(earlier == null || earlier.equals(wire), "two values, one constant: " + earlier + " and " + wire + " give " + name);
    }
  }

  @Test
  void enumConstantsAreInjectiveOverEveryShortString() {
    String[] alphabet = {"a", "z", "x", "X", "A", "_", "0", "9", "-", " ", "\u00e9", "\ud83d\ude00", "\u0000"};
    List<String> all = new ArrayList<>(List.of(""));
    List<String> previous = List.of("");
    for (int length = 1; length <= 4; length++) {
      List<String> next = new ArrayList<>();
      for (String prefix : previous) {
        for (String letter : alphabet) {
          next.add(prefix + letter);
        }
      }
      all.addAll(next);
      previous = next;
    }
    Map<String, String> seen = new HashMap<>();
    checkConstants(all, seen);
    assertEquals(all.size(), seen.size());
    assertTrue(all.size() > 30_000, "strings tried: " + all.size());
  }

  @Test
  void enumConstantsAreInjectiveOverRandomStrings() {
    Random random = new Random(20261220L);
    Map<String, String> seen = new HashMap<>();
    Set<String> wires = new HashSet<>();
    for (int n = 0; n < 200_000; n++) {
      StringBuilder wire = new StringBuilder();
      int length = random.nextInt(12);
      for (int i = 0; i < length; i++) {
        int pick = random.nextInt(10);
        if (pick < 4) {
          wire.append("ax_X0-".charAt(random.nextInt(6)));
        } else if (pick < 6) {
          wire.append((char) ('a' + random.nextInt(26)));
        } else if (pick < 8) {
          wire.append((char) (0x20 + random.nextInt(0x5f)));
        } else {
          int cp = random.nextInt(0x10ffff + 1);
          if (cp >= 0xd800 && cp <= 0xdfff) {
            cp = 0xe000;
          }
          wire.appendCodePoint(cp);
        }
      }
      wires.add(wire.toString());
    }
    checkConstants(wires, seen);
    assertEquals(wires.size(), seen.size());
  }

  @Test
  void membersAreInjectiveAndNeverRefused() {
    Random random = new Random(7L);
    Map<String, String> seen = new HashMap<>();
    List<String> words = new ArrayList<>(JavaNames.RESERVED_WORDS);
    words.addAll(JavaNames.RECORD_FORBIDDEN);
    words.addAll(JavaNames.MEMBER_TAKEN);
    words.addAll(List.of("x", "with", "args", "ctx", "value"));
    for (int n = 0; n < 50_000; n++) {
      String camel = random.nextInt(3) == 0 ? words.get(random.nextInt(words.size())) : randomCamel(random);
      if (!camel.matches("[a-z][A-Za-z0-9]*")) {
        continue;
      }
      String member = JavaNames.member(camel);
      String method = JavaNames.method(camel);
      for (String name : List.of(member, method)) {
        assertTrue(isIdentifier(name), name);
      }
      assertFalse(JavaNames.RECORD_FORBIDDEN.contains(member) || JavaNames.MEMBER_TAKEN.contains(member), member);
      String earlier = seen.put(member, camel);
      assertTrue(earlier == null || earlier.equals(camel), earlier + " and " + camel + " give " + member);
    }
  }

  private static String randomCamel(Random random) {
    StringBuilder out = new StringBuilder().append((char) ('a' + random.nextInt(26)));
    int length = random.nextInt(6);
    for (int i = 0; i < length; i++) {
      int pick = random.nextInt(3);
      out.append(pick == 0 ? (char) ('A' + random.nextInt(26)) : pick == 1 ? (char) ('a' + random.nextInt(26)) : (char) ('0' + random.nextInt(10)));
    }
    return out.toString();
  }

  // ----- nested types -----

  private static final String[] INTERFACES = {"Billing", "Provider", "Blocking", "ChargeArgs", "ChargeInput", "PayArgs", "Args", "Input", "X"};
  private static final String[] METHODS = {"charge", "pay", "x", "charge_args", "args", "input", "provider", "blocking", "audit"};
  private static final String[] TYPES = {
      "Provider", "Blocking", "ChargeArgs", "ChargeInput", "PayArgs", "PayInput", "Billing", "Receipt", "Args", "Input", "ChargeArgsArgs",
      "X", "XArgs", "AuditInput", "Audit"};

  private static Description randomDescription(Random random) {
    String name = INTERFACES[random.nextInt(INTERFACES.length)];
    Set<String> methodNames = new HashSet<>();
    int methods = random.nextInt(5);
    for (int i = 0; i < methods; i++) {
      methodNames.add(METHODS[random.nextInt(METHODS.length)]);
    }
    Map<String, DeclaredError> errors = new TreeMap<>();
    Map<String, NamedType> types = new TreeMap<>();
    int count = random.nextInt(6);
    for (int i = 0; i < count; i++) {
      String type = TYPES[random.nextInt(TYPES.length)];
      if (errors.containsKey(type) || types.containsKey(type)) {
        continue;
      }
      if (random.nextBoolean()) {
        errors.put(type, DeclaredError.withoutDetails());
      } else {
        types.put(type, new NamedType.Enumeration(List.of("a")));
      }
    }
    return describe(name, new ArrayList<>(new java.util.TreeSet<>(methodNames)), errors, types);
  }

  private static Description describe(String name, List<String> methods, Map<String, DeclaredError> errors, Map<String, NamedType> types) {
    List<Method> list = new ArrayList<>();
    for (String method : new java.util.TreeSet<>(methods)) {
      list.add(new Method(method, List.of(), Optional.empty(), List.of()));
    }
    return new Description(name, "1.0.0", list, errors, types);
  }

  private static void checkDistinct(Description d, NestedNames.Assigned assigned) {
    Map<String, String> owners = new HashMap<>();
    for (Map.Entry<String, String> entry : assigned.all().entrySet()) {
      String earlier = owners.put(entry.getValue(), entry.getKey());
      assertTrue(earlier == null, d.name() + ": " + earlier + " and " + entry.getKey() + " are both " + entry.getValue());
      assertNotEquals(d.name(), entry.getValue(), "a nested type named like its interface: " + entry.getKey());
    }
  }

  @Test
  void reservedNamesNeverMeetAndNeverMove() {
    Random random = new Random(42L);
    int moved = 0;
    for (int n = 0; n < 20_000; n++) {
      Description before = randomDescription(random);
      NestedNames.Assigned names = NestedNames.RESERVED.assign(before);
      checkDistinct(before, names);
      for (Method method : before.methods()) {
        String args = JavaNames.pascal(method.name()) + "Args";
        assertEquals(args.equals(before.name()) ? args + "_" : args, names.args(method.name()));
      }
      // A later minor version adds a method: no existing name changes what it denotes.
      String added = METHODS[random.nextInt(METHODS.length)];
      if (before.methods().stream().anyMatch(m -> m.name().equals(added))) {
        continue;
      }
      List<String> methods = new ArrayList<>();
      before.methods().forEach(m -> methods.add(m.name()));
      methods.add(added);
      Description after = describe(before.name(), methods, before.errors(), before.types());
      NestedNames.Assigned later = NestedNames.RESERVED.assign(after);
      checkDistinct(after, later);
      Map<String, String> was = names.all();
      Map<String, String> now = later.all();
      for (Map.Entry<String, String> entry : was.entrySet()) {
        assertEquals(entry.getValue(), now.get(entry.getKey()), "reserved rule moved " + entry.getKey() + " when " + added + " was added to " + before);
      }
      // The same change under the claim-order rule.
      Map<String, String> claimedBefore = ClaimOrderNames.RULE.assign(before).all();
      Map<String, String> claimedAfter = ClaimOrderNames.RULE.assign(after).all();
      for (Map.Entry<String, String> entry : claimedBefore.entrySet()) {
        if (!entry.getValue().equals(claimedAfter.get(entry.getKey()))) {
          moved++;
          break;
        }
      }
    }
    // The claim-order rule renames an existing type in some of these changes; the reserved rule in none.
    assertTrue(moved > 0, "claim order never moved a name");
    System.out.println("names: of 20000 random descriptions, adding a method moved an existing nested name under the claim-order rule in "
        + moved + " and under the reserved rule in 0");
  }

  @Test
  void theReservedRuleByExample() {
    Map<String, DeclaredError> noErrors = Map.of();
    Map<String, NamedType> types = new LinkedHashMap<>();
    types.put("Billing", new NamedType.Enumeration(List.of("a")));
    types.put("Blocking", new NamedType.Enumeration(List.of("a")));
    types.put("ChargeArgs", new NamedType.Enumeration(List.of("a")));
    types.put("Provider", new NamedType.Enumeration(List.of("a")));
    types.put("Receipt", new NamedType.Enumeration(List.of("a")));
    types.put("WAGON", new NamedType.Enumeration(List.of("a")));
    types.put("EnumDesc", new NamedType.Enumeration(List.of("a")));
    NestedNames.Assigned billing = NestedNames.RESERVED.assign(describe("Billing", List.of("pay"), noErrors, types));
    assertEquals("WAGON_", billing.type("WAGON"));
    assertEquals("EnumDesc_", billing.type("EnumDesc"));
    assertEquals("Billing__", billing.type("Billing"));
    assertEquals("Blocking_", billing.type("Blocking"));
    assertEquals("ChargeArgs_", billing.type("ChargeArgs"));
    assertEquals("Provider_", billing.type("Provider"));
    assertEquals("Receipt", billing.type("Receipt"));
    assertEquals("Provider", billing.provider());
    assertEquals("PayArgs", billing.args("pay"));
    NestedNames.Assigned provider = NestedNames.RESERVED.assign(describe("Provider", List.of("charge"), noErrors, Map.of("Provider",
        new NamedType.Enumeration(List.of("a")))));
    assertEquals("Provider_", provider.provider());
    assertEquals("Provider__", provider.type("Provider"));
    NestedNames.Assigned chargeArgs = NestedNames.RESERVED.assign(describe("ChargeArgs", List.of("charge"), noErrors, Map.of("ChargeArgs",
        new NamedType.Enumeration(List.of("a")))));
    assertEquals("ChargeArgs_", chargeArgs.args("charge"));
    assertEquals("ChargeArgs__", chargeArgs.type("ChargeArgs"));
    assertEquals("ChargeInput", chargeArgs.input("charge"));
  }
}
