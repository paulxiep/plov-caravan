package prepare;

/** A stand-in for the code of a consumer; see the pom. */
public final class Prep {
    private Prep() {}

    public static String greeting() {
        return "prepared";
    }

    public static void main(String[] args) {
        System.out.println(greeting());
    }
}
