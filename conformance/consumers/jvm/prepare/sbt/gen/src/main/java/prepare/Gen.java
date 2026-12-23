package prepare;

/** A stand-in for the generator's launcher in the consumers' build; see ../../../../build.sbt. */
public final class Gen {
  private Gen() {}

  public static void main(String[] args) {
    System.out.println("prepared generator");
  }
}
